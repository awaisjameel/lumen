package media

import (
	"context"
	"io"
	"slices"
	"strconv"
	"time"

	"lumen/internal/core"
	"lumen/internal/media/vips"
)

// Inspect reads optional metadata and the streams present in a media file.
func (d Decoders) Inspect(ctx context.Context, path string, kind core.Kind) (core.MediaInspection, error) {
	info := core.MediaInspection{Tracks: []core.MediaTrack{}}
	if kind == core.KindVideo {
		p, err := d.inspectVideo(ctx, path)
		if err != nil {
			return info, err
		}
		info = p.inspection
		info.Tracks = slices.Clone(info.Tracks)
		return info, nil
	}
	family := contentFamily(path)
	switch family {
	case core.FamilyRAW:
		return d.rawInspection(ctx, path)
	case core.FamilyJXL:
		return d.jxlInspection(ctx, path)
	default: // read below, by the readers of the common formats
	}
	if pages, err := vips.Pages(path); err == nil {
		info.Pages = pages
	}
	if profile, err := vips.Profile(path); err == nil && len(profile) > 0 {
		info.HasProfile, info.Profile = true, profileName(profile)
	}
	f, err := core.OpenShared(path)
	if err != nil {
		return info, err
	}
	defer f.Close()
	readPhotoEXIF(f, exifFormats[family]).inspection(&info)
	return info, nil
}

var textSubtitles = map[string]bool{"subrip": true, "ass": true, "ssa": true, "webvtt": true, "mov_text": true, "text": true}

func (p ffprobeOutput) inspection() core.MediaInspection {
	info := core.MediaInspection{Tracks: []core.MediaTrack{}}
	for _, s := range p.Streams {
		if s.CodecType == "video" && info.FrameRate == "" {
			info.FrameRate = s.FrameRate
		}
		kind := core.TrackKind(s.CodecType)
		if kind != core.TrackAudio && kind != core.TrackSubtitle {
			continue
		}
		supported := kind == core.TrackAudio || textSubtitles[s.CodecName]
		info.Tracks = append(info.Tracks, core.MediaTrack{Index: s.Index, Kind: kind, Codec: s.CodecName, Language: s.Tags["language"], Title: s.Tags["title"], Supported: supported})
	}
	return info
}

func (d Decoders) inspectVideo(ctx context.Context, path string) (videoProbe, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return d.probeFile(ctx, path)
}

// Subtitles converts an admitted text stream to local WebVTT.
func (d Decoders) Subtitles(ctx context.Context, path string, index int, at int64, out io.Writer) error {
	if d.FFmpeg == "" {
		return ErrUnsupported
	}
	p, err := d.inspectVideo(ctx, path)
	if err != nil {
		return err
	}
	if !p.supportsTrack(index, core.TrackSubtitle) {
		return ErrUnsupported
	}
	return runTool(ctx, d.FFmpeg, out, ffmpegArgs("-ss", ssTime(at), "-i", path, "-map", "0:"+strconv.Itoa(index), "-f", "webvtt", "-")...)
}
