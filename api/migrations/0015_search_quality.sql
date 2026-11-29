-- Search quality: an English full-text index next to the literal one.
--
-- chunks.tsv ('simple': every word as written, no stemming, no stop words)
-- stays for exact matches and codes such as RFI-042, C/7 or part numbers.
-- chunks.tsv_en ('english': stemmed, stop words dropped) lets a question
-- match by its telling words in any form: "fire reports" finds "report",
-- "does the building meet fire safety requirements" finds a passage about
-- fire safety without "does", "the" or "meet" in it. Search ORs the query's
-- terms against it and ranks by how many of them a passage covers.
--
-- A stored generated column + GIN, built once here and kept by Postgres on
-- every insert (the worker writes chunks; nothing else changes).
ALTER TABLE chunks ADD COLUMN tsv_en tsvector GENERATED ALWAYS AS (to_tsvector('english', content)) STORED;
CREATE INDEX chunks_tsv_en ON chunks USING gin (tsv_en);
