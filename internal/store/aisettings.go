package store

import (
	"context"
	"database/sql"
	"slices"

	"lumen/internal/core"
)

// FaceGrouping is how the user has faces grouped into people. A stored value
// that is none of the choices (edited by hand) reads as the default.
func (s *Store) FaceGrouping(ctx context.Context) (core.FaceGrouping, error) {
	least, err := s.PersonMinPhotos(ctx)
	if err != nil {
		return core.FaceGrouping{}, err
	}
	match, err := s.Int(ctx, core.SettingFaceMatch, core.FaceMatchDefault)
	if err != nil {
		return core.FaceGrouping{}, err
	}
	if match < core.FaceMatchMin || match > core.FaceMatchMax {
		match = core.FaceMatchDefault
	}
	clarity, err := choice(ctx, s, core.SettingFaceClarity, core.FaceClarities(), core.FaceClarityBalanced)
	return core.FaceGrouping{Match: match, Clarity: clarity, MinPhotos: least}, err
}

// SetFaceMatch stores how alike faces must be, held to the allowed range.
func (s *Store) SetFaceMatch(ctx context.Context, match int) error {
	return s.SetInt(ctx, core.SettingFaceMatch, min(max(match, core.FaceMatchMin), core.FaceMatchMax))
}

// SetFaceClarity stores how clear a face must be to start someone new.
func (s *Store) SetFaceClarity(ctx context.Context, clarity core.FaceClarity) error {
	return setChoice(ctx, s, core.SettingFaceClarity, core.FaceClarities(), core.FaceClarityBalanced, clarity)
}

// SearchBreadth is how far a search by meaning goes on.
func (s *Store) SearchBreadth(ctx context.Context) (core.SearchBreadth, error) {
	return choice(ctx, s, core.SettingSearchBreadth, core.SearchBreadths(), core.SearchBalanced)
}

// SetSearchBreadth stores how far a search by meaning goes on.
func (s *Store) SetSearchBreadth(ctx context.Context, breadth core.SearchBreadth) error {
	return setChoice(ctx, s, core.SettingSearchBreadth, core.SearchBreadths(), core.SearchBalanced, breadth)
}

// choice reads a setting that is one of choices, or def if it is none.
func choice[T ~string](ctx context.Context, s *Store, key string, choices []T, def T) (T, error) {
	v, ok, err := s.setting(ctx, key)
	if err != nil || !ok || !slices.Contains(choices, T(v)) {
		return def, err
	}
	return T(v), nil
}

// setChoice stores one of choices; anything else is held to def.
func setChoice[T ~string](ctx context.Context, s *Store, key string, choices []T, def, v T) error {
	if !slices.Contains(choices, v) {
		v = def
	}
	return s.setSetting(ctx, key, string(v))
}

// DissolveAutoPeople lets go of the people only the AI made, if g asks more of
// a match than the grouping they were made with: clustering never takes a
// placed face away, so they are grouped afresh instead. Anyone the user has a
// say in stays whole: named, corrected, blocked, given a picture or a
// relationship, or chosen in a smart album. It reports whether anyone went,
// and remembers g, so an interrupted change is finished at the next start.
func (s *Store) DissolveAutoPeople(ctx context.Context, g core.FaceGrouping) (bool, error) {
	var dissolved bool
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var made core.FaceGrouping
		err := tx.QueryRowContext(ctx, "SELECT matching, clarity FROM face_grouping WHERE id = 1").Scan(&made.Match, &made.Clarity)
		if err != nil {
			return err
		}
		if made.Match == g.Match && made.Clarity == g.Clarity {
			return nil
		}
		if _, err := tx.ExecContext(ctx, "UPDATE face_grouping SET matching = ?, clarity = ? WHERE id = 1", g.Match, g.Clarity); err != nil {
			return err
		}
		choices := core.FaceClarities()
		if g.Match <= made.Match && slices.Index(choices, g.Clarity) <= slices.Index(choices, made.Clarity) {
			return nil // looser: the groups there are can only grow
		}
		theirs := `person_id IN (SELECT p.id FROM people p WHERE p.name IS NULL AND p.cover_face IS NULL
				AND NOT ` + userKnown("p") + ` AND NOT ` + userSorted("p.id") + ` AND NOT ` + labelBlocked(core.BlockPerson, "p.id") + `
				AND NOT EXISTS (SELECT 1 FROM albums WHERE kind = 'smart' AND ` + rulePerson + ` = p.id))`
		var assets int64
		if err := tx.QueryRowContext(ctx, "SELECT count(DISTINCT asset_id) FROM faces WHERE "+theirs).Scan(&assets); err != nil || assets == 0 {
			return err
		}
		if err := markKeptCountsForChange(ctx, tx, assets); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE faces SET person_id = NULL, assigned_by = NULL WHERE "+theirs); err != nil {
			return err
		}
		dissolved = true
		return dropEmptyPeople(ctx, tx)
	})
	return dissolved, err
}
