/// "Zeptat se" on the tablet: the patient asks in their own words and gets back
/// sentences of their approved plan, never new text. Web application /planno
/// (namespace FHIRSERVER, Basic auth), created by planno.script.
///
/// IRIS Vector Search: Planno.Veta holds the sentences with a VECTOR column,
/// embeddings come from Embedded Python (fastembed, multilingual MiniLM, runs
/// inside IRIS), ranking is VECTOR_COSINE in SQL.
///
/// A question is compared to typical questions per plan area first (question to
/// question matches much better than question to statement), then to the
/// patient's own sentences, and to phrases about feeling unwell.
Class Planno.Otazky Extends %CSP.REST
{

Parameter CONTENTTYPE = "application/json";

Parameter CHARSET = "utf-8";

Parameter CONVERTINPUTSTREAM = 1;

Parameter MODEL = "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2";

/// A question this close to a typical question of an area is about that area.
Parameter PRAHOBLAST = 0.7;

/// Without an area: a sentence this close is the answer.
Parameter PRAHVETA = 0.6;

/// A question this close to a phrase about feeling unwell offers "Je mi špatně".
Parameter PRAHSPATNE = 0.6;

XData UrlMap [ XMLNamespace = "http://www.intersystems.com/urlmap" ]
{
<Routes>
<Route Url="/otazka" Method="POST" Call="Otazka"/>
<Route Url="/stav" Method="GET" Call="Stav"/>
</Routes>
}

/// Body: {"pacient": "<uuid>", "dotaz": "kdy můžu jíst",
///        "vety": [{"id": "...", "oblast": "jidlo_piti", "text": "Teď nic nejezte."}]}
/// (vety = everything the tablet shows now). Answer:
/// {"odpoved": "oblast" | "veta" | "spatne" | "nevim", "oblast": "jidlo_piti", "id": "<veta>",
///  "skore": 0.71, "kandidati": [{"id", "oblast", "skore"}], "poradi": [ids of the area's sentences, closest first]}
ClassMethod Otazka() As %Status
{
	set body = {}.%FromJSON(%request.Content)
	set pac = body.pacient, dotaz = $zstrip(body.dotaz, "<>WC")
	if (pac = "") || ($extract(pac) = "_") || (dotaz = "") || ($length(dotaz) > 500) || '$isobject(body.vety) {
		set %response.Status = ..#HTTP400BADREQUEST
		write {"error": "pacient, dotaz (max 500 znaků) a vety jsou povinné"}.%ToJSON()
		quit $$$OK
	}
	for {
		set sc = ..Srovnej(pac, body.vety)  quit:$$$ISERR(sc)
		set sc = ..Srovnej("_spatne", ..Spatne())  quit:$$$ISERR(sc)
		set sc = ..Srovnej("_oblasti", ..Oblasti())
		quit
	}
	quit:$$$ISERR(sc) sc

	set q = ..Vektory([(dotaz)]).%Get(0)
	set kandidati = ..Nejblizsi(pac, q, 3)
	set oblast = ..Nejblizsi("_oblasti", q, 1).%Get(0)
	set spatne = ..Nejblizsi("_spatne", q, 1).%Get(0)
	set sv = $select(kandidati.%Size(): kandidati.%Get(0).skore, 1: -1)
	set so = $select($isobject(oblast): oblast.skore, 1: -1)
	set ss = $select($isobject(spatne): spatne.skore, 1: -1)

	set out = {"odpoved": "nevim", "oblast": null, "id": null, "skore": (sv), "kandidati": (kandidati)}
	if (ss >= ..#PRAHSPATNE) && (ss > so) && (ss > sv) {
		set out.odpoved = "spatne", out.skore = ss
	} elseif (so >= ..#PRAHOBLAST) && (oblast.oblast = "") {
		// a typical question the plan never answers (going home, visits)
		set out.skore = so
	} elseif so >= ..#PRAHOBLAST {
		set out.odpoved = "oblast", out.oblast = oblast.oblast, out.skore = so
	} elseif sv >= ..#PRAHVETA {
		set out.odpoved = "veta", out.id = kandidati.%Get(0).id, out.oblast = kandidati.%Get(0).oblast
	}

	// The area's sentences, closest first (the tablet shows the first few).
	set out.poradi = []
	if out.oblast '= "" {
		set rs = ##class(%SQL.Statement).%ExecDirect(, "SELECT TOP 20 Klic FROM Planno.Veta WHERE Pacient = ? AND Oblast = ? ORDER BY VECTOR_COSINE(Vec, TO_VECTOR(?, FLOAT, 384)) DESC", pac, out.oblast, q)
		while rs.%Next() {
			do out.poradi.%Push(rs.Klic)
		}
	}

	set log = ##class(Planno.Otazka).%New()
	set log.Pacient = pac, log.Dotaz = dotaz, log.Odpoved = out.odpoved, log.Skore = out.skore
	set log.Klic = $select(out.id '= "": out.id, 1: out.oblast)
	do log.%Save()

	write out.%ToJSON()
	quit $$$OK
}

/// Loads the model in this process and says what is indexed.
ClassMethod Stav() As %Status
{
	set t = $zhorolog
	do ..Vektory(["test"])
	set rs = ##class(%SQL.Statement).%ExecDirect(, "SELECT COUNT(*) AS N, COUNT(DISTINCT Pacient) AS P FROM Planno.Veta WHERE SUBSTRING(Pacient, 1, 1) <> '_'")
	if rs.%SQLCODE < 0 quit $$$ERROR($$$SQLError, rs.%SQLCODE, rs.%Message)
	do rs.%Next()
	write {"model": (..#MODEL), "vet": (+rs.N), "pacientu": (+rs.P), "ms": (+$fnumber($zhorolog - t * 1000, "", 0))}.%ToJSON()
	quit $$$OK
}

/// Keeps the patient's rows equal to vety: embeds only new or changed texts,
/// deletes the rest.
ClassMethod Srovnej(pac As %String, vety As %DynamicArray) As %Status
{
	set rs = ##class(%SQL.Statement).%ExecDirect(, "SELECT ID, Klic, Oblast, Text FROM Planno.Veta WHERE Pacient = ?", pac)
	if rs.%SQLCODE < 0 quit $$$ERROR($$$SQLError, rs.%SQLCODE, rs.%Message)
	while rs.%Next() {
		set mam(rs.Klic) = $listbuild(rs.ID, rs.Oblast_$char(0)_rs.Text)
	}
	set nove = []
	set it = vety.%GetIterator()
	while it.%GetNext(, .v) {
		continue:'$isobject(v)
		set k = v.id, t = v.text
		continue:(k = "")||(t = "")||$data(chci(k))
		set chci(k) = 1
		if $data(mam(k), x) {
			continue:($listget(x, 2) = (v.oblast_$char(0)_t))
			do ##class(Planno.Veta).%DeleteId($listget(x, 1))
		}
		do nove.%Push(v)
	}
	set k = ""
	for {
		set k = $order(mam(k), 1, x)
		quit:k=""
		do:'$data(chci(k)) ##class(Planno.Veta).%DeleteId($listget(x, 1))
	}
	quit:nove.%Size()=0 $$$OK

	set texty = []
	for i = 0:1:nove.%Size() - 1 {
		do texty.%Push(nove.%Get(i).text)
	}
	set vek = ..Vektory(texty)
	set st = ##class(%SQL.Statement).%New()
	set sc = st.%Prepare("INSERT INTO Planno.Veta (Pacient, Klic, Oblast, Text, Vec) VALUES (?, ?, ?, ?, TO_VECTOR(?, FLOAT, 384))")
	quit:$$$ISERR(sc) sc
	for i = 0:1:nove.%Size() - 1 {
		set v = nove.%Get(i)
		set r = st.%Execute(pac, v.id, v.oblast, v.text, vek.%Get(i))
		if r.%SQLCODE < 0 return $$$ERROR($$$SQLError, r.%SQLCODE, r.%Message)
	}
	quit $$$OK
}

ClassMethod Nejblizsi(pac As %String, vec As %String, n As %Integer) As %DynamicArray
{
	set out = []
	set rs = ##class(%SQL.Statement).%ExecDirect(, "SELECT TOP "_(+n)_" Klic, Oblast, VECTOR_COSINE(Vec, TO_VECTOR(?, FLOAT, 384)) AS Skore FROM Planno.Veta WHERE Pacient = ? ORDER BY Skore DESC", vec, pac)
	while rs.%Next() {
		do out.%Push({"id": (rs.Klic), "oblast": (rs.Oblast), "skore": (+$fnumber(rs.Skore, "", 3))})
	}
	quit out
}

/// Phrases about feeling unwell or needing help. A question closer to one of
/// them than to anything in the plan is not answered from the plan.
ClassMethod Spatne() As %DynamicArray
{
	quit ..Seznam("", $listbuild("Je mi špatně.", "Je mi zle.", "Bolí mě to.", "Mám velké bolesti.", "Bolí mě břicho.",
		"Nemůžu dýchat.", "Točí se mi hlava.", "Chce se mi zvracet.", "Je mi na zvracení.", "Zvracím.", "Je mi nevolno.", "Krvácím.", "Mám horečku, je mi zima a třesu se.",
		"Bolí mě na hrudi.", "Upadl jsem.", "Bojím se.", "Potřebuji sestru.", "Potřebuji pomoc."))
}

/// Typical questions per plan area (codes of plan.Oblast in the backend).
ClassMethod Oblasti() As %DynamicArray
{
	set out = []
	do ..Seznam("jidlo_piti", $listbuild("Kdy můžu jíst?", "Můžu jíst?", "Můžu se napít?", "Můžu pít vodu?", "Jsem nalačno?",
		"Kdy dostanu najíst?", "Mám hlad, můžu něco sníst?", "Proč nesmím jíst?", "Kdy můžu pít?", "Mám žízeň."), out)
	do ..Seznam("dieta", $listbuild("Jakou mám dietu?", "Co můžu jíst?", "Co budu mít k jídlu?", "Jaké jídlo dostanu?", "Co bude k obědu?"), out)
	do ..Seznam("mobilita", $listbuild("Kdy můžu vstát?", "Můžu chodit?", "Smím vstát z postele?", "Můžu se projít?",
		"Můžu jít sám na záchod?", "Můžu na záchod?", "Musím ležet?", "Můžu se posadit?"), out)
	do ..Seznam("operace", $listbuild("Kdy jdu na operaci?", "Kdy jdu na sál?", "Jakou budu mít operaci?", "Kdy mě budou operovat?",
		"Bude operace dnes?", "Kdy bude zákrok?"), out)
	do ..Seznam("priprava", $listbuild("Co mám udělat před operací?", "Jak se připravit na operaci?", "Co mě čeká před zákrokem?",
		"Musím se před operací osprchovat?", "Co musím udělat před vyšetřením?"), out)
	do ..Seznam("konzilia", $listbuild("Přijde za mnou lékař?", "Kdy přijde doktor?", "Kdo za mnou přijde?", "Půjdu k jinému lékaři?"), out)
	do ..Seznam("odbery", $listbuild("Kdy mi vezmou krev?", "Budou mi brát krev?", "Kdy bude odběr?", "Kdy mi budou brát krev?"), out)
	do ..Seznam("ct_uzv", $listbuild("Kdy bude CT?", "Kdy jdu na ultrazvuk?", "Jaké vyšetření mě čeká?", "Kdy půjdu na vyšetření?", "Kdy bude rentgen?"), out)
	do ..Seznam("leky", $listbuild("Jaké dostanu léky?", "Kdy dostanu prášky?", "Jaké léky beru?", "Dostanu infuzi?",
		"Dostanu něco na bolest?", "Kdy si mám vzít tabletku?", "Mám dostat lék?", "Dostanu dnes nějaký lék?",
		"Dostanu něco na spaní?", "Dostanu prášek na tlak?", "Dostanu něco proti nevolnosti?", "Mám nějaký lék na zvracení?"), out)
	do ..Seznam("vysledky", $listbuild("Jaké mám výsledky?", "Jak dopadly testy?", "Jsou výsledky v pořádku?", "Kdy budou výsledky?"), out)
	do ..Seznam("zmena", $listbuild("Co se změnilo?", "Proč se plán změnil?", "Je něco nového?"), out)
	// Not in the plan at all: answered "zeptejte se sestry" instead of the nearest area.
	do ..Seznam("", $listbuild("Kdy půjdu domů?", "Kdy mě propustí?", "Kdy můžu přijmout návštěvu?", "Kdy přijde rodina?",
		"Jak se jmenuje sestra?", "Jaké bude počasí?", "Kde je televize?", "Můžu si zavolat?", "Jaké je heslo na wifi?"), out)
	quit out
}

/// Each phrase also without diacritics: tablets often type "kdy muzu jist".
ClassMethod Seznam(oblast As %String, f As %List, out As %DynamicArray = "") As %DynamicArray
{
	set:out="" out = []
	for i = 1:1:$listlength(f) {
		set t = $list(f, i), a = ..BezDiakritiky(t)
		do out.%Push({"id": (oblast_"#"_i), "oblast": (oblast), "text": (t)})
		do:a'=t out.%Push({"id": (oblast_"#"_i_"a"), "oblast": (oblast), "text": (a)})
	}
	quit out
}

ClassMethod BezDiakritiky(t As %String) As %String
{
	quit $translate(t, "áčďéěíňóřšťúůýžÁČĎÉĚÍŇÓŘŠŤÚŮÝŽ", "acdeeinorstuuyzACDEEINORSTUUYZ")
}

/// One embedding per text, each as "0.1,0.2,…" for TO_VECTOR. The model is
/// loaded once per process and runs locally (files baked into the image).
ClassMethod Vektory(texty As %DynamicArray) As %DynamicArray
{
	quit [].%FromJSON(..VektoryPy(texty.%ToJSON()))
}

ClassMethod VektoryPy(json As %String) As %String [ Language = python ]
{
import builtins, json as j
m = getattr(builtins, "_planno_model", None)
if m is None:
    from fastembed import TextEmbedding
    m = TextEmbedding("sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2", cache_dir="/usr/irissys/mgr/fastembed")
    builtins._planno_model = m
return j.dumps([",".join("%.6f" % x for x in v) for v in m.embed(j.loads(json))])
}

}
