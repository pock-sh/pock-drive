-- How the worker indexes files under a folder (docs/api.md "Folder
-- policies"), set by an admin and inherited: the nearest folder at or above
-- a file with a value decides.
--   full:  everything is read, OCRed and embedded (the default).
--   light: pictures and other binaries (render frames) get their thumbnail
--          and preview only: no OCR, no passages, no embedding, found by
--          name. Documents and video/audio are still read in full, so a
--          render's master.mp4 keeps its frames, sound and transcript.
ALTER TABLE folder_policies
	ADD COLUMN indexing text CHECK (indexing IN ('full', 'light'));
