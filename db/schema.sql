-- PostgreSQL 13+ (gen_random_uuid je vestavěné)

-- PACIENTI A KARTY ---------------------------------------------------------

create table pacient (
    id              uuid primary key default gen_random_uuid(),
    karta_id        text not null,                 -- "FIKT-002" z JSON (unikátní jen mezi aktivními, viz index níž)
    jmeno           text not null,
    pokoj           text,
    sim_cas         timestamptz not null,          -- aktuální simulovaný čas pacienta
    archivovan_at   timestamptz,
    vytvoreno_at    timestamptz not null default now(),
    -- dětský režim: null = podle věku z karty (pacient.vek < 18), true/false = sestra přepnula ručně
    dite            boolean,
    -- profil dítěte pro dětskou parafrázi: 'strach_krev','citlivy','autismus'
    profil          text[] not null default '{}'
);
-- Stejná karta smí být jen u jednoho aktivního pacienta. Archivovaný zůstává; když se
-- jeho karta nahraje znovu, vznikne nový pacient (verze 1).
create unique index pacient_karta_aktivni on pacient (karta_id) where archivovan_at is null;

-- každé nahrání JSON karty = nová verze, nic se nepřepisuje; platí nejvyšší verze
create table karta_verze (
    id              uuid primary key default gen_random_uuid(),
    pacient_id      uuid not null references pacient(id),
    verze           int  not null,
    data            jsonb not null,                -- původní JSON beze změn
    nahrano_at      timestamptz not null default now(),
    unique (pacient_id, verze)
);

-- živé změny zadané sestrou (posunutá operace, horečka, nová ordinace)
create table doplneny_zaznam (
    id              text not null,                 -- "S01", "S02"… v rámci pacienta; nesmí kolidovat s id z karty (O01, U01…)
    pacient_id      uuid not null references pacient(id),
    druh            text not null check (druh in ('ordinace','udalost','historie')),
    udalost_id      text,                          -- u druh='historie': ke které události z karty (např. "U07")
    data            jsonb not null,                -- stejný tvar jako odpovídající položka v kartě
    znamo_od        timestamptz not null,
    sdeleni         text not null check (sdeleni in ('lze_sdelit','po_uvolneni_lekarem','az_po_osobnim_sdeleni')),
    zadal           text,
    vytvoreno_at    timestamptz not null default now(),
    check ((druh = 'historie') = (udalost_id is not null)),
    primary key (pacient_id, id)
);

create index on doplneny_zaznam (pacient_id, znamo_od);

-- ČÍSELNÍKY ----------------------------------------------------------------
-- Kódy diet a texty k CT podle fáze jsou v kódu (internal/plan/ciselniky.go),
-- ne v tabulkách: mění se jen s šablonami a testy je kontrolují spolu s nimi.

-- PLÁNY A SCHVALOVÁNÍ ------------------------------------------------------

create table plan (
    id              uuid primary key default gen_random_uuid(),
    pacient_id      uuid not null references pacient(id),
    karta_verze_id  uuid not null references karta_verze(id),
    sim_cas         timestamptz not null,          -- pro jaký okamžik byl sestaven
    stav            text not null check (stav in ('koncept','schvaleny','nahrazeny')),
    predchozi_id    uuid references plan(id),      -- poslední schválený, proti kterému se počítá změna
    vytvoreno_at    timestamptz not null default now(),
    schvalil        text,                          -- jméno sestry (bez přihlášení jen text)
    schvaleno_at    timestamptz,
    -- nahrazený může být dřív schválený i nikdy neschválený koncept
    check (stav <> 'koncept'   or schvaleno_at is null),
    check (stav <> 'schvaleny' or schvaleno_at is not null)
);

-- pacient má nejvýš jeden koncept a jeden platný schválený plán
create unique index plan_jeden_koncept   on plan (pacient_id) where stav = 'koncept';
create unique index plan_jeden_schvaleny on plan (pacient_id) where stav = 'schvaleny';

create table plan_veta (
    id              uuid primary key default gen_random_uuid(),
    plan_id         uuid not null references plan(id) on delete cascade,
    oblast          text not null check (oblast in (
                        'jidlo_piti','dieta','mobilita','operace','priprava',
                        'konzilia','odbery','ct_uzv','leky','vysledky','zmena')),
    poradi          int  not null,
    stav            text check (stav in ('ano','ne','nevime','zeptat_se')),   -- null u oblasti 'zmena'
    text            text not null,                 -- co uvidí pacient (po případné úpravě sestrou)
    text_puvodni    text not null,                 -- co vygenerovala šablona
    jednodussi      text[] not null default '{}',  -- 2–3 varianty pro „Nerozumím“
    zdroje          text[] not null,               -- id údajů: {'O04','U07','S01'}
    klic            text not null,                 -- stabilní klíč položky napříč plány (pro porovnání)
    cas             timestamptz,                   -- kdy událost proběhne (jen potvrzený čas)
    od              timestamptz,                   -- odkdy platí ordinace, která ještě nezačala
    "do"            timestamptz,                   -- dokdy ordinace platí (ne u lačnění), text ho uvádí
    -- pole z karty doslova, jen když je text obsahuje (plan.OrizniPodleTextu)
    nazev           text,                          -- název ordinace / události / výsledku
    duvod           text,                          -- důvod z karty
    lek             jsonb,                         -- {cesta, davkovani, ucel, duvod_stavu, novy} u léku
    -- dětská parafráze (jen u dítěte), schvaluje se spolu s plánem; ukazuje se jen ze schváleného plánu
    text_detsky     text,                          -- null = dítě uvidí `text`
    jednodussi_detske text[] not null default '{}',
    detsky_stav     text,                          -- null = připravuje se | 'ok' | 'puvodni' (AI vypnutá/selhala/porušila pravidlo) | 'upraveno' (sestra)
    detsky_profil   text,                          -- pro jaký profil vznikla, např. '7-12|autismus,strach_krev'
    check (cardinality(zdroje) > 0),
    check ((oblast = 'zmena') = (stav is null))
);

create index on plan_veta (plan_id, poradi);

-- mezipaměť dětských parafrází: stejná věta (oblast + stav + text) a stejný profil = stejný text,
-- aby se při každém přepočtu plánu nevolala AI znovu. Jen texty, které prošly kontrolou pravidel.
create table parafraze (
    zdroj_hash      text not null,                 -- sha256(oblast, stav, text)
    profil          text not null,                 -- '7-12|autismus,strach_krev'
    zdroj_text      text not null,
    text            text not null,
    jednodussi      text[] not null default '{}',
    model           text not null,
    vytvoreno_at    timestamptz not null default now(),
    primary key (zdroj_hash, profil)
);

-- PACIENT → SESTRA ---------------------------------------------------------

create table reakce (
    id              uuid primary key default gen_random_uuid(),
    plan_veta_id    uuid not null references plan_veta(id) on delete cascade,
    typ             text not null check (typ in ('rozumim','nerozumim')),
    pokus           int  not null default 1,       -- kolikáté „Nerozumím“ u této věty
    cas             timestamptz not null default now()
);

create index on reakce (plan_veta_id, cas);

create table upozorneni (
    id              uuid primary key default gen_random_uuid(),
    pacient_id      uuid not null references pacient(id),
    typ             text not null check (typ in ('je_mi_zle','zavolat_sestru','nerozumi')),
    plan_veta_id    uuid references plan_veta(id) on delete set null,
    vytvoreno_at    timestamptz not null default now(),
    prijato_at      timestamptz,    -- sestra klikla „Jdu tam“ (poplach zmizí, upozornění trvá do vyřízení)
    vyrizeno_at     timestamptz,
    vyridil         text
);

-- otevřená upozornění pro sesternu
create index upozorneni_otevrena on upozorneni (vytvoreno_at) where vyrizeno_at is null;

-- „vzal(a) jsem si lék“: pacient si na tabletu odškrtne lék, platí pro jeden simulovaný den.
-- Je to jen sdělení pacienta, ne záznam o podání. Zrušené odškrtnutí zůstává (zruseno_at).
create table vzati_leku (
    id              uuid primary key default gen_random_uuid(),
    pacient_id      uuid not null references pacient(id),
    ordinace_id     text not null,                 -- "O04", "S02": stejné napříč plány i verzemi karty
    den             date not null,                 -- simulovaný den pacienta (Europe/Prague)
    sim_cas         timestamptz not null,          -- simulovaný čas odškrtnutí
    vytvoreno_at    timestamptz not null default now(),
    zruseno_at      timestamptz
);

create unique index vzati_leku_platne on vzati_leku (pacient_id, ordinace_id, den) where zruseno_at is null;

-- PÁROVÁNÍ -----------------------------------------------------------------

create table parovaci_kod (
    id              uuid primary key default gen_random_uuid(),
    kod             text not null check (kod ~ '^[0-9]{6}$'),   -- QR obsahuje URL s tímto kódem
    pacient_id      uuid not null references pacient(id),
    plati_do        timestamptz not null,          -- now() + 10 min
    pouzit_at       timestamptz,
    vytvoreno_at    timestamptz not null default now()
);

-- nepoužitý kód musí být unikátní; prošlé nepoužité kódy aplikace před generováním smaže
create unique index parovaci_kod_aktivni on parovaci_kod (kod) where pouzit_at is null;

create table session (
    token_hash      text primary key,              -- sha256 tokenu; v cookie je samotný token
    pacient_id      uuid not null references pacient(id),
    vytvoreno_at    timestamptz not null default now(),
    naposledy_at    timestamptz,
    zruseno_at      timestamptz,                   -- sestra odebrala tablet
    pin_hash        text,                          -- argon2id PIN místo přístupového klíče; nastavuje se jednou
    passkey_volby   jsonb,                         -- rozběhnutá registrace / odemknutí klíčem (challenge), po dokončení null
    pin_chyby       int not null default 0         -- špatné PINy při odemykání za sebou; po 5. se session zruší
);

create index on session (pacient_id) where zruseno_at is null;

-- Přístupový klíč (passkey) tabletu. Bez klíče ani PINu tablet kromě GET /api/pacient nic nedostane.
create table passkey (
    id              bytea primary key,             -- credential ID
    session_hash    text not null references session(token_hash),
    pacient_id      uuid not null references pacient(id),
    data            jsonb not null,                -- webauthn.Credential (veřejný klíč, počítadlo, příznaky)
    vytvoreno_at    timestamptz not null default now()
);

create index on passkey (session_hash);

-- ROZŠÍŘENÍ ----------------------------------------------------------------

create table audit_log (
    id              bigserial primary key,
    pacient_id      uuid references pacient(id),
    kdo             text,
    akce            text not null,                 -- 'nahrani_karty','zmena_casu','novy_udaj','uprava_vety','schvaleni',…
    data            jsonb,
    cas             timestamptz not null default now()
);

create index on audit_log (pacient_id, cas);
