CREATE SCHEMA "drôle ""de"
;;
CREATE TYPE humeur AS ENUM ('gai', 'l''autre')
;;
CREATE TYPE point3 AS (x int, y numeric(6,2))
;;
CREATE DOMAIN positif AS integer DEFAULT 1 CHECK (VALUE > 0)
;;
CREATE FUNCTION double(n integer) RETURNS integer LANGUAGE sql IMMUTABLE AS $$ SELECT n * 2; $$
;;
CREATE TABLE joueurs (id serial PRIMARY KEY, nom text COLLATE "C" NOT NULL UNIQUE, h humeur DEFAULT 'gai', p point3, n positif, solde numeric(12,3), r double precision,
 vu timestamptz, duree interval, peau bytea, uuid uuid, infos jsonb, mots text[], deux integer GENERATED ALWAYS AS (double(n)) STORED, CHECK (length(nom) < 50))
;;
INSERT INTO joueurs (nom, h, p, n, solde, r, vu, duree, peau, uuid, infos, mots) VALUES
 (E'zé\t\\N\n🎮', 'l''autre', '(1,2.50)', 3, -12.500, 0.1::float8+0.2, '2026-01-02 03:04:05.678901+05', '1 mon 2 days 03:04', '\x00ff0a', '6b1f0c1e-8f5b-4f0e-9d5b-1a2b3c4d5e6f', '{"a": [1, null]}', ARRAY['x', NULL, 'NULL']),
 ('', NULL, NULL, NULL, 'NaN', 'Infinity', 'infinity', NULL, '', NULL, 'null', '{}')
;;
CREATE TABLE "drôle ""de"."Ma table; DROP" (id integer GENERATED ALWAYS AS IDENTITY (START WITH 10 INCREMENT BY 5) PRIMARY KEY, joueur integer REFERENCES joueurs ON DELETE CASCADE DEFERRABLE, "a b" money)
;;
INSERT INTO "drôle ""de"."Ma table; DROP" (joueur, "a b") VALUES (1, 12.34), (2, NULL)
;;
CREATE TABLE vide ()
;;
CREATE UNLOGGED TABLE compte (n int)
;;
CREATE INDEX "par solde" ON joueurs (solde DESC, lower(nom)) WHERE solde > 0
;;
CREATE VIEW z_vue AS SELECT id, nom, deux FROM joueurs
;;
CREATE VIEW a_vue AS SELECT * FROM z_vue
;;
CREATE MATERIALIZED VIEW gardee AS SELECT count(*) AS n FROM joueurs
;;
CREATE UNIQUE INDEX sur_gardee ON gardee (n)
;;
CREATE FUNCTION compter() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO public.compte VALUES (1); RETURN NEW; END $$
;;
CREATE TRIGGER compte AFTER INSERT ON joueurs FOR EACH ROW EXECUTE FUNCTION compter()
;;
CREATE FUNCTION de_vue() RETURNS SETOF a_vue LANGUAGE sql AS $$ SELECT * FROM public.a_vue $$
;;
CREATE AGGREGATE somme(int) (SFUNC = int4pl, STYPE = int)
;;
ALTER TABLE compte ENABLE ROW LEVEL SECURITY
