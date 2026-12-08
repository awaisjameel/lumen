-- Keep the external-content index when only the model version changes.
-- The old entry still has to be removed before a text or document ID change.
DROP TRIGGER ocr_text_before_update;
DROP TRIGGER ocr_text_after_update;

CREATE TRIGGER ocr_text_before_update BEFORE UPDATE ON ocr_text
WHEN OLD.rowid IS NOT NEW.rowid OR OLD.text IS NOT NEW.text BEGIN
  DELETE FROM ocr_fts WHERE docid = OLD.rowid;
END;

CREATE TRIGGER ocr_text_after_update AFTER UPDATE ON ocr_text
WHEN OLD.rowid IS NOT NEW.rowid OR OLD.text IS NOT NEW.text BEGIN
  INSERT INTO ocr_fts (docid, text) VALUES (NEW.rowid, NEW.text);
END;
