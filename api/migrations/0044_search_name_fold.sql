-- Search matches names whatever their accents: "cafe" finds "Café",
-- "resume" finds "Résumé". drive_fold puts a name in Unicode NFC first (a
-- name uploaded from macOS arrives decomposed: "e" + U+0301, which no table
-- folds), lower-cases it and folds accented Latin letters onto their base
-- letter, one for one (the same table as core.foldFrom / core.foldTo, and
-- core.foldName normalises to NFC too; TestFoldMatchesMigration keeps them
-- equal).
--
-- New function only: nothing is rewritten. Its trigram index, which serves
-- the name passes' LIKE as nodes_name_trgm (0008) served ILIKE on the raw
-- name, is built by 0045 without a transaction (CREATE INDEX CONCURRENTLY),
-- so writes to nodes are never blocked for the build. Search is correct
-- without the index, only slower.
SET LOCAL lock_timeout = '5s';

CREATE FUNCTION drive_fold(text) RETURNS text
IMMUTABLE STRICT PARALLEL SAFE LANGUAGE sql AS $$
    SELECT translate(lower(normalize($1, NFC)),
        'àáâãäåçèéêëìíîïñòóôõöùúûüýÿāăąćĉċčďēĕėęěĝğġģĥĩīĭįĵķĺļľńņňōŏőŕŗřśŝşšţťũūŭůűųŵŷźżžơưǎǐǒǔǖǘǚǜǟǡǧǩǫǭǰǵǹǻȁȃȅȇȉȋȍȏȑȓȕȗșțȟȧȩȫȭȯȱȳøđłħŧı',
        'aaaaaaceeeeiiiinooooouuuuyyaaaccccdeeeeegggghiiiijklllnnnooorrrssssttuuuuuuwyzzzouaiouuuuuaagkoojgnaaaeeiioorruusthaeooooyodlhti')
$$;
