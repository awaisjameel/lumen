package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"time"

	"lumen/internal/core"
)

// ErrNotFound is returned when an asset, album, person, tag or face does not
// exist (or no longer does), or an asset is not visible.
var ErrNotFound = errors.New("not found")

// ErrInvalidFilter means a view names no supported timeline filter.
var ErrInvalidFilter = errors.New("invalid library filter")

// UnavailableAssets identifies stored vectors that must not compete for search
// results. Keep their embeddings so restored sources become searchable again.
func (s *Store) UnavailableAssets(ctx context.Context) (map[int64]bool, error) {
	ids, err := queryAll(ctx, s.r, scanID, unavailableSQL)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// unavailableSQL lists the assets that are not visible: the hidden, trashed
// or missing ones, from the assets_unavailable partial index (migration 0038,
// which needs its clause spelled as baseVisibleOf spells it), and the blocked
// ones. An asset can be both, which UnavailableAssets' map absorbs.
var unavailableSQL = "SELECT id FROM assets WHERE NOT (" + baseVisibleOf("") + ") UNION ALL SELECT asset_id FROM blocked_assets"

// VisibilityRevision changes whenever which assets are visible can change:
// assets coming, going, hidden or missing, and blocks or anything a block
// covers by (migration 0016). Search checks it before reusing its
// excluded-ID cache; the indexer, before saying only tags or people changed.
func (s *Store) VisibilityRevision(ctx context.Context) (int64, error) {
	var revision int64
	err := s.r.QueryRowContext(ctx, "SELECT visible_value FROM event_revision WHERE id = 1").Scan(&revision)
	return revision, err
}

const calendarDaySQL = "strftime('%Y-%m-%d', taken_at, 'unixepoch')"

var recountDayCountsSQL = `DELETE FROM day_counts;
	INSERT INTO day_counts(day, total, favourites, videos)
	SELECT COALESCE(` + calendarDaySQL + `, ''), count(*), sum(favourite = 1), sum(kind = 'video')
	FROM assets WHERE ` + visible + ` GROUP BY ` + calendarDaySQL + `;`

// DayBuckets counts the view's assets per calendar day, newest day first.
// The grid builds its entire layout, and the timeline scrubber, from this
// list. AI tags count from minScore up.
func (s *Store) DayBuckets(ctx context.Context, v core.View, minScore float64) ([]core.DayBucket, error) {
	if trashView(v) {
		return s.trashDayBuckets(ctx, v, minScore)
	}
	if v.Kind == "" && v.Tag == 0 && v.Person == 0 && v.Album == 0 && v.Place == 0 && v.Event == 0 &&
		(v.Filter == core.FilterAll || v.Filter == core.FilterPhotos || v.Filter == core.FilterFavourites || v.Filter == core.FilterVideos) {
		return keptDayBuckets(ctx, s.r, v.Filter)
	}
	return s.dayBucketsCounted(ctx, v, minScore)
}

func keptDayBuckets(ctx context.Context, db querier, filter core.Filter) ([]core.DayBucket, error) {
	column := "total"
	switch filter {
	case core.FilterPhotos:
		column = "(total - videos)"
	case core.FilterFavourites:
		column = "favourites"
	case core.FilterVideos:
		column = "videos"
	default:
	}
	return queryAll(ctx, db, func(r *sql.Rows) (b core.DayBucket, err error) {
		err = r.Scan(&b.Day, &b.Count)
		return b, err
	}, "SELECT NULLIF(day, '') AS day, "+column+" FROM day_counts WHERE "+column+" > 0 ORDER BY day DESC")
}

// dayBucketsCounted remains the reference for views narrowed beyond a timeline filter.
func (s *Store) dayBucketsCounted(ctx context.Context, v core.View, minScore float64) ([]core.DayBucket, error) {
	where, args, err := s.viewSQL(ctx, v, minScore)
	if err != nil {
		return nil, err
	}
	return queryAll(ctx, s.r, func(r *sql.Rows) (b core.DayBucket, err error) {
		err = r.Scan(&b.Day, &b.Count)
		return b, err
	}, `SELECT `+calendarDaySQL+` AS day, count(*)
		FROM assets WHERE `+where+` GROUP BY day ORDER BY day DESC`, args...)
}

// The Trash is grouped by the day each item was moved there, in this PC's
// time zone, newest first; inside a day the most recently trashed comes
// first. trashed_at is a moment (Unix seconds), so its day is found here
// rather than by SQLite, whose idea of local time need not be Go's.

// trashView reports whether v is the Trash itself, the one view grouped so.
func trashView(v core.View) bool {
	return v.Filter == core.FilterTrash && v.Tag == 0 && v.Person == 0 && v.Album == 0 && v.Place == 0 && v.Event == 0
}

// trashDay is the day, YYYY-MM-DD, that the moment at falls on.
func (s *Store) trashDay(at int64) string {
	return time.Unix(at, 0).In(s.zone).Format(time.DateOnly)
}

// trashDayBuckets counts the Trash's items per day they were trashed on.
// Items trashed together share a second, so the rows read are few.
func (s *Store) trashDayBuckets(ctx context.Context, v core.View, minScore float64) ([]core.DayBucket, error) {
	where, args, err := s.viewSQL(ctx, v, minScore)
	if err != nil {
		return nil, err
	}
	type moment struct {
		at    int64
		count int
	}
	moments, err := queryAll(ctx, s.r, func(r *sql.Rows) (m moment, err error) {
		err = r.Scan(&m.at, &m.count)
		return m, err
	}, `SELECT trashed_at, count(*) FROM assets WHERE `+where+` GROUP BY trashed_at ORDER BY trashed_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	out := []core.DayBucket{}
	for _, m := range moments {
		day := s.trashDay(m.at)
		if n := len(out); n > 0 && out[n-1].Day == day {
			out[n-1].Count += m.count
		} else {
			out = append(out, core.DayBucket{Day: day, Count: m.count})
		}
	}
	return out, nil
}

// trashColumns name a Trash item by its files, in trashFields order: the
// first file's path (in the order Delete from disk reads them), and the size
// and number of all of them.
const trashColumns = `COALESCE((SELECT path FROM files WHERE asset_id = assets.id ORDER BY path, id LIMIT 1), ''),
	(SELECT COALESCE(sum(size), 0) FROM files WHERE asset_id = assets.id),
	(SELECT count(*) FROM files WHERE asset_id = assets.id)`

// viewOrder is the order a view's grid shows its assets in.
func viewOrder(v core.View) string {
	return viewDateColumn(v) + " DESC, id DESC"
}

func viewDateColumn(v core.View) string {
	if trashView(v) {
		return "trashed_at"
	}
	return "taken_at"
}

// viewSQL is the WHERE clause (and its arguments) selecting a view's assets.
func (s *Store) viewSQL(ctx context.Context, v core.View, minScore float64) (where string, args []any, err error) {
	switch v.Filter {
	case core.FilterAll, core.FilterPhotos, core.FilterVideos, core.FilterFavourites, core.FilterTrash:
	default:
		return "", nil, ErrInvalidFilter
	}
	if v.Kind != "" && v.Kind != core.KindPhoto && v.Kind != core.KindVideo {
		return "", nil, ErrInvalidFilter
	}
	targets := []struct {
		kind core.BlockKind
		id   int64
	}{{core.BlockTag, v.Tag}, {core.BlockPerson, v.Person}, {core.BlockAlbum, v.Album}, {core.BlockPlace, v.Place}}
	for _, target := range targets {
		if target.id == 0 {
			continue
		}
		blocked, err := s.IsBlocked(ctx, target.kind, target.id)
		if err != nil {
			return "", nil, err
		}
		if blocked {
			return "", nil, ErrNotFound
		}
	}
	where, args, err = s.viewFilterSQL(ctx, v, minScore)
	if err != nil {
		return "", nil, err
	}
	// The view's kind intersects the base filter, including a smart album's own rule.
	if v.Kind != "" {
		where += " AND kind = ?"
		args = append(args, v.Kind)
	}
	// A label-only block can be committed after the checks above, before the
	// grid query runs. Check its targets again in that query's snapshot.
	for _, target := range targets {
		if target.id != 0 {
			where += " AND NOT " + labelBlocked(target.kind, "?")
			args = append(args, target.id)
		}
	}
	if v.Event != 0 {
		// The event is a run of photos, so its block is the one holding them.
		where += " AND NOT " + eventBlocked("assets")
	}
	return where, args, nil
}

func (s *Store) viewFilterSQL(ctx context.Context, v core.View, minScore float64) (where string, args []any, err error) {
	if v.Album != 0 {
		a, err := album(ctx, s.r, v.Album)
		if err != nil {
			return "", nil, err
		}
		where, args = albumFilter(a).where(minScore)
		return where, args, nil
	}
	if v.Place != 0 {
		var ok bool
		if err := s.r.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM places WHERE id = ? AND NOT "+placeBlocked("places.id")+")",
			v.Place).Scan(&ok); err != nil {
			return "", nil, err
		}
		if !ok {
			return "", nil, ErrNotFound
		}
	}
	f := assetFilter{tag: v.Tag, person: v.Person, place: v.Place}
	if v.Event != 0 {
		gap, err := s.EventGapHours(ctx)
		if err != nil {
			return "", nil, err
		}
		event, err := s.Event(ctx, v.Event, gap)
		if err != nil {
			return "", nil, err
		}
		f.event = &event
	}
	switch v.Filter {
	case core.FilterAll:
	case core.FilterTrash:
		f.trash = true
	case core.FilterFavourites:
		f.favourites = true
	case core.FilterVideos:
		f.kind = core.KindVideo
	case core.FilterPhotos:
		f.kind = core.KindPhoto
	}
	where, args = f.where(minScore)
	return where, args, nil
}

// assetFilter narrows the visible assets, for a view of the timeline or a
// smart album's rule. Zero fields match everything.
type assetFilter struct {
	kind       core.Kind
	favourites bool
	from, to   string // inclusive calendar days, YYYY-MM-DD (validated by the caller)
	tag        int64  // carrying this tag (AI tags from minScore up)
	person     int64  // showing this person
	place      int64  // near this city
	event      *core.Event
	album      int64 // in this manual album
	trash      bool  // the Trash's assets instead of the visible ones
}

// where is the filter as a WHERE clause for the assets table, with only
// bound values. It starts with visible (or trashed), so the grid's queries
// use the assets_timeline (or assets_trash) index.
func (f assetFilter) where(minScore float64) (where string, args []any) {
	where, args = visible, []any{}
	if f.trash {
		where = trashed
	}
	if f.kind != "" {
		where += " AND kind = ?"
		args = append(args, f.kind)
	}
	if f.favourites {
		where += " AND favourite = 1"
	}
	if day, err := time.Parse(time.DateOnly, f.from); err == nil {
		where += " AND taken_at >= ?"
		args = append(args, day.Unix())
	}
	if day, err := time.Parse(time.DateOnly, f.to); err == nil {
		where += " AND taken_at < ?"
		args = append(args, day.AddDate(0, 0, 1).Unix())
	}
	if f.tag != 0 {
		where += " AND id IN (SELECT x.asset_id FROM asset_tags x WHERE x.tag_id = ? AND " + tagApplies + ")"
		args = append(args, f.tag, minScore)
	}
	if f.person != 0 {
		where += " AND id IN (SELECT f.asset_id FROM faces f WHERE f.person_id = ? AND " + faceShown + ")"
		args = append(args, f.person)
	}
	if f.place != 0 {
		where += " AND place_id = ?"
		args = append(args, f.place)
	}
	if f.event != nil {
		bounds, boundArgs := eventBounds(f.event)
		where += " AND " + bounds
		args = append(args, boundArgs...)
	}
	if f.album != 0 {
		where += " AND id IN (SELECT asset_id FROM album_items WHERE album_id = ?)"
		args = append(args, f.album)
	}
	return where, args
}

// DayItems returns the view's grid items for the days from..to inclusive
// (YYYY-MM-DD, either order), grouped by day, newest first.
func (s *Store) DayItems(ctx context.Context, from, to string, v core.View, minScore float64) ([]core.DayItems, error) {
	a, err := time.Parse(time.DateOnly, from)
	if err != nil {
		return nil, err
	}
	b, err := time.Parse(time.DateOnly, to)
	if err != nil {
		return nil, err
	}
	if a.After(b) {
		a, b = b, a
	}
	where, args, err := s.viewSQL(ctx, v, minScore)
	if err != nil {
		return nil, err
	}
	bounds, days := s.dayBounds(v, a, b), dayGrid{trash: trashView(v)}
	where += " AND " + bounds.sql
	args = append(args, bounds.start, bounds.end)
	out := []core.DayItems{}
	err = s.read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, days.query(v, where), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		var places []dayPlaces // beside out, one per day
		for rows.Next() {
			it, takenAt, place, err := days.scan(rows)
			if err != nil {
				return err
			}
			day := time.Unix(takenAt, 0).UTC().Format(time.DateOnly)
			if days.trash {
				day = s.trashDay(takenAt)
			}
			if n := len(out); n == 0 || out[n-1].Day != day {
				out = append(out, core.DayItems{Day: day})
				places = append(places, dayPlaces{})
			}
			out[len(out)-1].Items = append(out[len(out)-1].Items, it)
			places[len(places)-1].add(place)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		return s.nameDayPlaces(ctx, tx, out, places)
	})
	return out, err
}

type dayBoundaries struct {
	sql        string
	start, end int64
}

// dayBounds uses local calendar midnights for the Trash, including days with
// a clock change. Photo dates already represent the camera's wall clock.
func (s *Store) dayBounds(v core.View, from, to time.Time) dayBoundaries {
	zone := time.UTC
	if trashView(v) {
		zone = s.zone
	}
	start := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, zone).Unix()
	end := time.Date(to.Year(), to.Month(), to.Day()+1, 0, 0, 0, 0, zone).Unix()
	date := viewDateColumn(v)
	return dayBoundaries{date + " >= ? AND " + date + " < ?", start, end}
}

type dayGrid struct{ trash bool }

func (g dayGrid) query(view core.View, where string) string {
	columns := "id, " + viewDateColumn(view) + ", " + gridColumns
	if g.trash {
		columns += ", " + trashColumns
	} else {
		columns += ", COALESCE(place_id, 0)"
	}
	return "SELECT " + columns + " FROM assets WHERE " + where + " ORDER BY " + viewOrder(view)
}

func (g dayGrid) scan(rows *sql.Rows) (item core.GridItem, at, place int64, err error) {
	fields := append([]any{&item.ID, &at}, gridFields(&item)...)
	if g.trash {
		fields = append(fields, &item.Name, &item.Size, &item.Files)
	} else {
		fields = append(fields, &place)
	}
	err = rows.Scan(fields...)
	if g.trash {
		item.Name = filepath.Base(item.Name)
	}
	return item, at, place, err
}

// TimelinePage materialises only one aligned page of the chosen day. An
// anchor can locate a selected asset again after a change moves its index.
func (s *Store) TimelinePage(ctx context.Context, day string, view core.View, minScore float64, start int, anchor int64) (core.DayPage, error) {
	var page core.DayPage
	when, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return page, err
	}
	if start < 0 || start%core.DayPageSize != 0 || anchor < 0 {
		return page, ErrInvalidFilter
	}
	where, args, err := s.viewSQL(ctx, view, minScore)
	if err != nil {
		return page, err
	}
	bounds, grid := s.dayBounds(view, when, when), dayGrid{trash: trashView(view)}
	where += " AND " + bounds.sql
	args = append(args, bounds.start, bounds.end)
	err = s.read(ctx, func(tx *sql.Tx) error {
		if anchor > 0 {
			rank, err := timelineRank(ctx, tx, viewDateColumn(view), where, args, anchor)
			if err != nil {
				return err
			}
			if rank < 0 {
				page.Start = -1
				return nil
			}
			start = rank / core.DayPageSize * core.DayPageSize
		}
		page.Start = start
		page.Items, err = queryAll(ctx, tx, func(rows *sql.Rows) (core.GridItem, error) {
			item, _, _, err := grid.scan(rows)
			return item, err
		}, grid.query(view, where)+" LIMIT ? OFFSET ?", append(slices.Clone(args), core.DayPageSize, start)...)
		if err != nil || start != 0 || grid.trash {
			return err
		}
		page.Place, err = s.timelineDayPlace(ctx, tx, where, args, viewOrder(view))
		return err
	})
	return page, err
}

func timelineRank(ctx context.Context, tx *sql.Tx, date, where string, args []any, anchor int64) (int, error) {
	var at int64
	err := tx.QueryRowContext(ctx, "SELECT "+date+" FROM assets WHERE "+where+" AND id = ?",
		append(slices.Clone(args), anchor)...).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return -1, nil
	}
	if err != nil {
		return -1, err
	}
	var rank int
	err = tx.QueryRowContext(ctx, "SELECT count(*) FROM assets WHERE "+where+" AND ("+date+", id) > (?, ?)",
		append(slices.Clone(args), at, anchor)...).Scan(&rank)
	return rank, err
}

func (s *Store) timelineDayPlace(ctx context.Context, tx *sql.Tx, where string, args []any, order string) (string, error) {
	var places dayPlaces
	rows, err := tx.QueryContext(ctx, "SELECT place_id FROM assets WHERE "+where+
		" AND place_id IS NOT NULL ORDER BY "+order, args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return "", err
		}
		places.add(id)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	var day [1]core.DayItems
	err = s.nameDayPlaces(ctx, tx, day[:], []dayPlaces{places})
	return day[0].Place, err
}

// dayPlaces counts a day's items by place, remembering which came first, so
// the most common place wins and a tie goes to the newest item's.
type dayPlaces struct {
	order []int64
	count map[int64]int
}

func (d *dayPlaces) add(place int64) {
	if place == 0 {
		return
	}
	if d.count == nil {
		d.count = map[int64]int{}
	}
	if d.count[place] == 0 {
		d.order = append(d.order, place)
	}
	d.count[place]++
}

func (d *dayPlaces) most() int64 {
	var best int64
	for _, place := range d.order {
		if d.count[place] > d.count[best] {
			best = place
		}
	}
	return best
}

// nameDayPlaces names each day by its most common place. A place whose name
// is blocked names no day, as it names no event.
func (s *Store) nameDayPlaces(ctx context.Context, tx *sql.Tx, days []core.DayItems, places []dayPlaces) error {
	most := make([]int64, len(days))
	var ids []any
	for i := range places {
		if most[i] = places[i].most(); most[i] != 0 && !slices.Contains(ids, any(most[i])) {
			ids = append(ids, most[i])
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, name FROM places WHERE id IN (`+placeholders(len(ids))+`)
		AND NOT `+placeBlocked("places.id"), ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	names := map[int64]string{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return err
		}
		names[id] = name
	}
	for i := range days {
		days[i].Place = names[most[i]]
	}
	return rows.Err()
}

// gridColumns are the columns a core.GridItem needs besides its id, in
// gridFields order.
const gridColumns = "COALESCE(CASE WHEN display_rotation % 2 = 1 THEN height ELSE width END, 0), COALESCE(CASE WHEN display_rotation % 2 = 1 THEN width ELSE height END, 0), kind = 'video', COALESCE(duration_ms, 0), favourite, CASE WHEN thumb_version > 0 THEN thumb_version + display_version ELSE 0 END"

func gridFields(it *core.GridItem) []any {
	return []any{&it.W, &it.H, &it.Video, &it.Duration, &it.Favourite, &it.Thumb}
}

// GridItems returns the visible assets among ids, in the order given and
// repeats kept (search results arrive best match first).
func (s *Store) GridItems(ctx context.Context, ids []int64) ([]core.GridItem, error) {
	if len(ids) == 0 {
		return []core.GridItem{}, nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.r.QueryContext(ctx, `SELECT id, `+gridColumns+`
		FROM assets WHERE id IN (SELECT value FROM json_each(?)) AND `+visible, string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := make(map[int64]core.GridItem, len(ids))
	for rows.Next() {
		var it core.GridItem
		if err := rows.Scan(append([]any{&it.ID}, gridFields(&it)...)...); err != nil {
			return nil, err
		}
		found[it.ID] = it
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]core.GridItem, 0, len(found))
	for _, id := range ids {
		if it, ok := found[id]; ok {
			out = append(out, it)
		}
	}
	return out, nil
}

// AssetDetail returns everything the details panel shows for one asset.
func (s *Store) AssetDetail(ctx context.Context, id int64, unlocked bool) (core.AssetDetail, error) {
	var d core.AssetDetail
	err := s.read(ctx, func(tx *sql.Tx) (err error) {
		d, err = assetDetail(ctx, tx, id, unlocked)
		return err
	})
	return d, err
}

func assetDetail(ctx context.Context, q querier, id int64, unlocked bool) (core.AssetDetail, error) {
	var d core.AssetDetail
	d.Adjustment = &core.DisplayAdjustment{}
	var w, h sql.NullInt64
	var camera sql.NullString
	var duration sql.NullInt64
	var videoCodec, audioCodec sql.NullString
	var lat, lon, originalLat, originalLon sql.NullFloat64
	var originalAt sql.NullInt64
	var originalFrom sql.NullString
	var locationCorrected bool
	var thumb int64
	err := q.QueryRowContext(ctx, `SELECT id, kind, ext, taken_at, date_from, width, height, camera, lat, lon,
		CASE WHEN `+placeBlocked("assets.place_id")+` THEN 0 ELSE COALESCE(place_id, 0) END, favourite,
		duration_ms, video_codec, audio_codec, thumb_version, display_rotation, display_flip,
		original_taken_at, original_date_from, location_corrected, original_lat, original_lon
		FROM assets WHERE id = ? AND `+servableOf(unlocked), id).
		Scan(&d.ID, &d.Kind, &d.Ext, &d.TakenAt, &d.DateFrom, &w, &h, &camera, &lat, &lon, &d.PlaceID, &d.Favourite,
			&duration, &videoCodec, &audioCodec, &thumb, &d.Adjustment.Rotation, &d.Adjustment.Flip,
			&originalAt, &originalFrom, &locationCorrected, &originalLat, &originalLon)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	if err != nil {
		return d, err
	}
	d.Width, d.Height, d.Camera = int(w.Int64), int(h.Int64), camera.String
	if originalAt.Valid {
		d.OriginalDate = &core.OriginalDate{TakenAt: originalAt.Int64, From: core.DateSource(originalFrom.String)}
	}
	if locationCorrected {
		d.OriginalLocation = &core.OriginalLocation{}
		if originalLat.Valid && originalLon.Valid {
			d.OriginalLocation.Lat, d.OriginalLocation.Lon = &originalLat.Float64, &originalLon.Float64
		}
	}
	if lat.Valid && lon.Valid {
		d.Lat, d.Lon = &lat.Float64, &lon.Float64
	}
	var play core.Playback
	if d.Kind == core.KindVideo {
		play = core.PlaybackOf(d.Ext, videoCodec.String, audioCodec.String)
		d.Video = &core.Video{Duration: duration.Int64, Codec: videoCodec.String, Audio: audioCodec.String, Play: play}
	}
	d.Caps = core.CapsOf(d.Kind, d.Ext, thumb != 0, play)

	rows, err := q.QueryContext(ctx, "SELECT path, size FROM files WHERE asset_id = ? ORDER BY path", id)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p, &d.Size); err != nil {
			return d, err
		}
		d.Paths = append(d.Paths, p)
	}
	return d, rows.Err()
}

// MediaFile is what the media handler needs to serve an asset.
type MediaFile struct {
	Paths        []string // every copy on disk, the primary one (see primaryFile) first
	Ext          string
	Kind         core.Kind
	Orientation  int
	ThumbVersion int
	VideoCodec   string
	AudioCodec   string
	Duration     int64
}

// AssetFile returns what serving an asset needs, with every file it is in:
// if one copy is on a drive that is not plugged in, another may be.
func (s *Store) AssetFile(ctx context.Context, id int64, unlocked bool) (MediaFile, error) {
	var m MediaFile
	err := s.read(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT ext, kind, orientation, thumb_version,
			COALESCE(video_codec, ''), COALESCE(audio_codec, ''), COALESCE(duration_ms, 0)
			FROM assets WHERE id = ? AND `+servableOf(unlocked), id).
			Scan(&m.Ext, &m.Kind, &m.Orientation, &m.ThumbVersion, &m.VideoCodec, &m.AudioCodec, &m.Duration)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		m.Paths, err = queryAll(ctx, tx, func(r *sql.Rows) (p string, err error) {
			err = r.Scan(&p)
			return p, err
		}, "SELECT path FROM files WHERE asset_id = ? ORDER BY id", id)
		if err == nil && len(m.Paths) == 0 {
			err = ErrNotFound
		}
		return err
	})
	return m, err
}

// SetFavourite marks or unmarks an asset as a favourite.
func (s *Store) SetFavourite(ctx context.Context, id int64, fav bool) error {
	return s.tx(ctx, func(tx *sql.Tx) error { return setFavourite(ctx, tx, id, fav) })
}

func setFavourite(ctx context.Context, tx *sql.Tx, id int64, fav bool) error {
	return affected(tx.ExecContext(ctx, "UPDATE assets SET favourite = ? WHERE id = ? AND "+present, fav, id))
}

// CountVisible returns how many assets the grid shows.
func (s *Store) CountVisible(ctx context.Context) (int, error) {
	return keptVisibleCount(ctx, s.r)
}

func keptVisibleCount(ctx context.Context, db querier) (int, error) {
	var n int
	err := db.QueryRowContext(ctx, "SELECT COALESCE(sum(total), 0) FROM day_counts").Scan(&n)
	return n, err
}

// trashed is what the Trash view shows: trashed, still on disk and not
// hidden, blocks ignored (a blocked photo is in the Trash like any other). It
// is spelled as the assets_trash partial index (migration 0020) spells it, so
// SQLite can use that index.
const trashed = "trashed_at IS NOT NULL AND missing_since IS NULL AND hidden = 0"

// servableOf is what the media handler, the details panel and Explorer
// accept: visible, or in the Trash, since the Trash's photos open in the
// Viewer, and while the Blocked screen is unlocked also the photos blocks
// cover, which its browser shows.
func servableOf(unlocked bool) string {
	if unlocked {
		return "(" + baseVisibleOf("") + " OR (" + trashed + "))"
	}
	return "(" + visible + " OR (" + trashed + "))"
}

// AssetVisible checks the servable predicate: the browse predicate used by
// grid queries, the Trash's, or while unlocked the Blocked screen's. Media
// handlers call this before serving even a cached thumbnail or video sprite.
func (s *Store) AssetVisible(ctx context.Context, id int64, unlocked bool) (bool, error) {
	var ok bool
	err := s.r.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM assets WHERE id = ? AND "+servableOf(unlocked)+")", id).Scan(&ok)
	return ok, err
}
