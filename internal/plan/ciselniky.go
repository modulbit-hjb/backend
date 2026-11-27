package plan

// Texts from 04_Podklady_chirurgie (Dietni_system_FN.docx, CT_bricha_podklady.docx),
// working drafts by the clinic. Kept verbatim; do not reword without the mentor.

type DietaInfo struct {
	Kod         string
	Nazev       string
	TextPacient string
	// SmiJist is false for liquid-only diets, so the fasting summary never says
	// "you may eat" for tea or broth.
	SmiJist bool
	// Kratce completes "Smíte jen …" for liquid-only diets.
	Kratce string
}

var Diety = map[string]DietaInfo{
	"0S":   {"0S", "Čajová", "Momentálně máte povoleny pouze určené tekutiny, například čaj. Jiné nápoje nebo jídlo konzumujte až po souhlasu zdravotnického personálu.", false, "pít čaj nebo jiné určené tekutiny"},
	"1S/B": {"1S/B", "Bujón", "Vaše strava je zatím omezena na bujón podle ordinace lékaře. Jedná se o součást postupného zavádění stravy.", false, "bujón"},
	"0":    {"0", "Tekutá", "Dostáváte tekutou stravu, zpravidla ve třech miskách. Zatím nejezte běžná pevná jídla.", true, ""},
	"0CH":  {"0CH", "Tekutá chirurgická", "Dostáváte tekutou stravu upravenou pro chirurgické pacienty. Její složení se liší od běžné tekuté diety.", true, ""},
	"1":    {"1", "Mletá", "Můžete jíst jídla upravená do měkké, mleté konzistence, která se snadněji konzumují.", true, ""},
	"2":    {"2", "Šetřící", "Dostáváte jídla připravená šetrným způsobem tak, aby co nejméně zatěžovala trávicí systém.", true, ""},
	"3":    {"3", "Racionální (běžná)", "Máte předepsanou běžnou nemocniční stravu bez zvláštního dietního omezení.", true, ""},
	"3N":   {"3N", "Nenadýmavá", "Dostáváte stravu s omezením potravin, které mohou způsobovat zvýšenou tvorbu plynů ve střevech.", true, ""},
	"4":    {"4", "S omezením tuků", "Vaše strava obsahuje omezené množství tuků. Jídla jsou připravována s ohledem na toto omezení.", true, ""},
	"5":    {"5", "Bezezbytková", "Dostáváte stravu s omezením vlákniny a nestravitelných zbytků, aby se snížilo množství střevního obsahu.", true, ""},
	"9":    {"9", "Diabetická", "Dostáváte stravu určenou pacientům s cukrovkou, s kontrolovaným množstvím a rozložením sacharidů.", true, ""},
	"11":   {"11", "Redukční", "Vaše strava má upravenou energetickou hodnotu s cílem omezit příjem energie.", true, ""},
	"14":   {"14", "Výběrová", "Máte předepsanou výběrovou stravu. Konkrétní výběr jídel a případná omezení Vám sdělí zdravotnický personál.", true, ""},
}

// CT phase texts, shown only for events whose name mentions CT.
const (
	ctIndikace  = "Lékař Vám doporučil CT vyšetření břicha. Pomůže podrobněji zjistit příčinu Vašich obtíží a rozhodnout o další léčbě."
	ctPriprava  = "Před CT Vám položíme několik otázek důležitých pro bezpečnost vyšetření. Odpovězte prosím co nejpřesněji."
	ctKontrast  = "Při vyšetření Vám může být do žíly podána kontrastní látka, díky které jsou některé struktury lépe viditelné. Při podání můžete krátce pocítit teplo nebo zvláštní chuť v ústech."
	ctTransport = "Na vyšetření Vás dopraví zdravotnický personál. Vyčkejte prosím na jeho pokyny."
	ctPrubeh    = "Budete ležet na vyšetřovacím stole, který se pohybuje skrz přístroj. Vyšetření nebolí. Personál Vás bude sledovat a může Vás požádat, abyste na chvíli zadržel(a) dech."
	ctPo        = "CT vyšetření skončilo. Lékař se seznámí s výsledkem a vysvětlí Vám další postup. Pokud se necítíte dobře, ihned to sdělte personálu."
)
