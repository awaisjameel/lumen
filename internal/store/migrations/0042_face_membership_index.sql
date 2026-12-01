-- Look up a person's membership of a photo without scanning their other faces.
-- The leading person_id still supports reads of the whole person.
DROP INDEX faces_by_person;
CREATE INDEX faces_by_person ON faces (person_id, asset_id);
