-- A new library tags photos at a confidence of 0.052 (65 on the setting's
-- slider), where it was 0.02. A library that never chose one follows, unless
-- something it hides can depend on a tag: raising the confidence would show
-- photos the user hid, so it keeps the old one as its own choice.
INSERT INTO settings(key, value)
  SELECT 'tag_confidence', '0.02'
  WHERE NOT EXISTS (SELECT 1 FROM settings WHERE key = 'tag_confidence')
    AND EXISTS (SELECT 1 FROM blocks WHERE kind IN ('tag', 'album'));

-- Storing the new default for a moment runs every trigger that follows the
-- confidence: selections, counts and sidecars. Absent again, it is the default.
INSERT INTO settings(key, value)
  SELECT 'tag_confidence', '0.052'
  WHERE NOT EXISTS (SELECT 1 FROM settings WHERE key = 'tag_confidence');
DELETE FROM settings WHERE key = 'tag_confidence' AND value = '0.052';

-- The counts' triggers spell the default out (see 0037); only it changes.
INSERT OR IGNORE INTO count_rebuild(name) VALUES ('tag_counts');
DROP TRIGGER tag_counts_match_insert;
DROP TRIGGER tag_counts_match_delete;
DROP TRIGGER tag_counts_match_removed;
DROP TRIGGER tag_counts_match_applied;
DROP TRIGGER tag_counts_asset_deleted;
DROP TRIGGER tag_counts_asset_visibility;
DROP TRIGGER tag_counts_block_insert;
DROP TRIGGER tag_counts_block_delete;
DROP TRIGGER tag_counts_confidence_added;
DROP TRIGGER tag_counts_confidence_deleted;
DROP TRIGGER tag_counts_confidence_changed;

CREATE TRIGGER tag_counts_match_insert AFTER INSERT ON asset_tags
WHEN NOT EXISTS (SELECT 1 FROM count_rebuild WHERE name = 'tag_counts') AND ((NEW.source = 'user' OR (NEW.source = 'ai' AND NEW.score >= COALESCE((SELECT CAST(value AS REAL) FROM settings WHERE key = 'tag_confidence'), 0.052))) AND EXISTS (SELECT 1 FROM assets a WHERE a.id = NEW.asset_id AND a.hidden = 0 AND a.trashed_at IS NULL AND a.missing_since IS NULL AND NOT EXISTS (SELECT 1 FROM blocked_assets b WHERE b.asset_id = a.id))) BEGIN
  UPDATE tag_counts SET n = n + 1 WHERE tag_id = NEW.tag_id;
END;

CREATE TRIGGER tag_counts_match_delete AFTER DELETE ON asset_tags
WHEN NOT EXISTS (SELECT 1 FROM count_rebuild WHERE name = 'tag_counts') AND ((OLD.source = 'user' OR (OLD.source = 'ai' AND OLD.score >= COALESCE((SELECT CAST(value AS REAL) FROM settings WHERE key = 'tag_confidence'), 0.052))) AND EXISTS (SELECT 1 FROM assets a WHERE a.id = OLD.asset_id AND a.hidden = 0 AND a.trashed_at IS NULL AND a.missing_since IS NULL AND NOT EXISTS (SELECT 1 FROM blocked_assets b WHERE b.asset_id = a.id))) BEGIN
  UPDATE tag_counts SET n = n - 1 WHERE tag_id = OLD.tag_id;
END;

CREATE TRIGGER tag_counts_match_removed AFTER UPDATE OF source, score, tag_id, asset_id ON asset_tags
WHEN NOT EXISTS (SELECT 1 FROM count_rebuild WHERE name = 'tag_counts') AND (COALESCE((OLD.source = 'user' OR (OLD.source = 'ai' AND OLD.score >= COALESCE((SELECT CAST(value AS REAL) FROM settings WHERE key = 'tag_confidence'), 0.052))), 0) AND (OLD.tag_id IS NOT NEW.tag_id OR OLD.asset_id IS NOT NEW.asset_id OR NOT COALESCE((NEW.source = 'user' OR (NEW.source = 'ai' AND NEW.score >= COALESCE((SELECT CAST(value AS REAL) FROM settings WHERE key = 'tag_confidence'), 0.052))), 0))) BEGIN
  UPDATE tag_counts SET n = n - 1 WHERE tag_id = OLD.tag_id AND EXISTS (SELECT 1 FROM assets a WHERE a.id = OLD.asset_id AND a.hidden = 0 AND a.trashed_at IS NULL AND a.missing_since IS NULL AND NOT EXISTS (SELECT 1 FROM blocked_assets b WHERE b.asset_id = a.id));
END;

CREATE TRIGGER tag_counts_match_applied AFTER UPDATE OF source, score, tag_id, asset_id ON asset_tags
WHEN NOT EXISTS (SELECT 1 FROM count_rebuild WHERE name = 'tag_counts') AND (COALESCE((NEW.source = 'user' OR (NEW.source = 'ai' AND NEW.score >= COALESCE((SELECT CAST(value AS REAL) FROM settings WHERE key = 'tag_confidence'), 0.052))), 0) AND (OLD.tag_id IS NOT NEW.tag_id OR OLD.asset_id IS NOT NEW.asset_id OR NOT COALESCE((OLD.source = 'user' OR (OLD.source = 'ai' AND OLD.score >= COALESCE((SELECT CAST(value AS REAL) FROM settings WHERE key = 'tag_confidence'), 0.052))), 0))) BEGIN
  UPDATE tag_counts SET n = n + 1 WHERE tag_id = NEW.tag_id AND EXISTS (SELECT 1 FROM assets a WHERE a.id = NEW.asset_id AND a.hidden = 0 AND a.trashed_at IS NULL AND a.missing_since IS NULL AND NOT EXISTS (SELECT 1 FROM blocked_assets b WHERE b.asset_id = a.id));
END;

CREATE TRIGGER tag_counts_asset_deleted BEFORE DELETE ON assets
WHEN NOT EXISTS (SELECT 1 FROM count_rebuild WHERE name = 'tag_counts') AND (OLD.hidden = 0 AND OLD.trashed_at IS NULL AND OLD.missing_since IS NULL AND NOT EXISTS (SELECT 1 FROM blocked_assets b WHERE b.asset_id = OLD.id)) BEGIN
  UPDATE tag_counts SET n = n - 1
  WHERE tag_id IN (SELECT x.tag_id FROM asset_tags x WHERE x.asset_id = OLD.id AND (x.source = 'user' OR (x.source = 'ai' AND x.score >= COALESCE((SELECT CAST(value AS REAL) FROM settings WHERE key = 'tag_confidence'), 0.052))));
END;

CREATE TRIGGER tag_counts_asset_visibility AFTER UPDATE OF hidden, trashed_at, missing_since ON assets
WHEN NOT EXISTS (SELECT 1 FROM count_rebuild WHERE name = 'tag_counts') AND ((OLD.hidden = 0 AND OLD.trashed_at IS NULL AND OLD.missing_since IS NULL) IS NOT (NEW.hidden = 0 AND NEW.trashed_at IS NULL AND NEW.missing_since IS NULL) AND NOT EXISTS (SELECT 1 FROM blocked_assets WHERE asset_id = NEW.id)) BEGIN
  UPDATE tag_counts SET n = n + CASE WHEN NEW.hidden = 0 AND NEW.trashed_at IS NULL AND NEW.missing_since IS NULL THEN 1 ELSE -1 END
  WHERE tag_id IN (SELECT x.tag_id FROM asset_tags x WHERE x.asset_id = NEW.id AND (x.source = 'user' OR (x.source = 'ai' AND x.score >= COALESCE((SELECT CAST(value AS REAL) FROM settings WHERE key = 'tag_confidence'), 0.052))));
END;

CREATE TRIGGER tag_counts_block_insert AFTER INSERT ON blocked_assets
WHEN NOT EXISTS (SELECT 1 FROM count_rebuild WHERE name = 'tag_counts') AND (EXISTS (SELECT 1 FROM assets a WHERE a.id = NEW.asset_id AND a.hidden = 0 AND a.trashed_at IS NULL AND a.missing_since IS NULL)) BEGIN
  UPDATE tag_counts SET n = n - 1
  WHERE tag_id IN (SELECT x.tag_id FROM asset_tags x WHERE x.asset_id = NEW.asset_id AND (x.source = 'user' OR (x.source = 'ai' AND x.score >= COALESCE((SELECT CAST(value AS REAL) FROM settings WHERE key = 'tag_confidence'), 0.052))));
END;

CREATE TRIGGER tag_counts_block_delete AFTER DELETE ON blocked_assets
WHEN NOT EXISTS (SELECT 1 FROM count_rebuild WHERE name = 'tag_counts') AND (EXISTS (SELECT 1 FROM assets a WHERE a.id = OLD.asset_id AND a.hidden = 0 AND a.trashed_at IS NULL AND a.missing_since IS NULL)) BEGIN
  UPDATE tag_counts SET n = n + 1
  WHERE tag_id IN (SELECT x.tag_id FROM asset_tags x WHERE x.asset_id = OLD.asset_id AND (x.source = 'user' OR (x.source = 'ai' AND x.score >= COALESCE((SELECT CAST(value AS REAL) FROM settings WHERE key = 'tag_confidence'), 0.052))));
END;

CREATE TRIGGER tag_counts_confidence_added AFTER INSERT ON settings
WHEN NOT EXISTS (SELECT 1 FROM count_rebuild WHERE name = 'tag_counts') AND (NEW.key = 'tag_confidence' AND COALESCE(CAST(NEW.value AS REAL), 0.052) IS NOT 0.052) BEGIN
  INSERT OR IGNORE INTO count_rebuild(name) VALUES ('tag_counts');
END;

CREATE TRIGGER tag_counts_confidence_deleted AFTER DELETE ON settings
WHEN NOT EXISTS (SELECT 1 FROM count_rebuild WHERE name = 'tag_counts') AND (OLD.key = 'tag_confidence' AND COALESCE(CAST(OLD.value AS REAL), 0.052) IS NOT 0.052) BEGIN
  INSERT OR IGNORE INTO count_rebuild(name) VALUES ('tag_counts');
END;

CREATE TRIGGER tag_counts_confidence_changed AFTER UPDATE OF key, value ON settings
WHEN NOT EXISTS (SELECT 1 FROM count_rebuild WHERE name = 'tag_counts') AND ((OLD.key = 'tag_confidence' OR NEW.key = 'tag_confidence') AND
  (CASE WHEN OLD.key = 'tag_confidence' THEN COALESCE(CAST(OLD.value AS REAL), 0.052) ELSE 0.052 END) IS NOT
  (CASE WHEN NEW.key = 'tag_confidence' THEN COALESCE(CAST(NEW.value AS REAL), 0.052) ELSE 0.052 END)) BEGIN
  INSERT OR IGNORE INTO count_rebuild(name) VALUES ('tag_counts');
END;

-- What the people there are were grouped with. A stricter choice regroups
-- those only the AI made (Store.DissolveAutoPeople). Matching was fixed at 50.
CREATE TABLE face_grouping (
  id       INTEGER PRIMARY KEY CHECK (id = 1),
  matching INTEGER NOT NULL,
  clarity  TEXT    NOT NULL
);
INSERT INTO face_grouping(id, matching, clarity) VALUES (1, 50, 'balanced');
