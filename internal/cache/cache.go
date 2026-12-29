// Package cache manages a recording's .ambix cache folder: meta.json for
// staleness checks, points.bin (written atomically via ambi.PointsWriter),
// markers.json (user data, never deleted on rebuild), and the spec/ directory.
//
// Cache folders live beside the recording (<recording>.ambix/) when writable,
// falling back to cache.fallback_dir / os.UserCacheDir()/ambix when the
// recording's directory is read-only (SPEC.md section 6, GOTCHAS.md 31).
package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/config"
)

const (
	// AppVersion is recorded in meta.json. Changing it invalidates older caches.
	AppVersion = "0.5.0"
	// MetaVersion is the schema version of meta.json.
	MetaVersion = 1
	// FingerprintBytes is how many bytes from the start and end of the source
	// recording are hashed for meta.json (SPEC.md section 6: 1 MB each).
	FingerprintBytes int64 = 1 << 20
)

// SourceFingerprint identifies a recording file without reading all of it.
type SourceFingerprint struct {
	Size            int64  `json:"size"`
	ModTimeUnixNano int64  `json:"mod_time_unix_nano"`
	ModTimeRFC3339  string `json:"mod_time"`
	HeadSHA256      string `json:"head_sha256"`
	TailSHA256      string `json:"tail_sha256"`
}

// ParamProvenance records one analysis setting's effective value and source.
type ParamProvenance struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	From  string `json:"from"`
}

// FormatMeta records the recording's audio format and effective layout.
type FormatMeta struct {
	SampleRate    int      `json:"sample_rate"`
	Channels      int      `json:"channels"`
	BitsPerSample int      `json:"bits_per_sample"`
	Float         bool     `json:"float"`
	Frames        int64    `json:"frames"`
	DataOffset    int64    `json:"data_offset"`
	RecMode       string   `json:"rec_mode,omitempty"`
	MicPosition   string   `json:"mic_position,omitempty"`
	Date          string   `json:"date,omitempty"`
	Time          string   `json:"time,omitempty"`
	TimeReference uint64   `json:"time_reference,omitempty"`
	LayoutID      string   `json:"layout_id"`
	LayoutFrom    string   `json:"layout_from"`
	LayoutTracks  []string `json:"layout_tracks"`
}

// AnalysisMeta records the effective parameters, resolved plan, level floor,
// and Ashlar provenance used to build points.bin.
type AnalysisMeta struct {
	Params     ambi.Params       `json:"params"`
	Plan       ambi.Plan         `json:"plan"`
	LevelMinDB float64           `json:"level_min_db"`
	Provenance []ParamProvenance `json:"provenance,omitempty"`
}

// Meta is the JSON document stored in <cache>/meta.json.
type Meta struct {
	MetaVersion         int               `json:"meta_version"`
	AppVersion          string            `json:"app_version"`
	Source              SourceFingerprint `json:"source"`
	Format              FormatMeta        `json:"format"`
	Analysis            AnalysisMeta      `json:"analysis"`
	PointsCount         uint64            `json:"points_count"`
	PointsLowConfidence uint64            `json:"points_low_confidence"`
	PointsClipped       int               `json:"points_clipped"`
	PointsFileSize      int64             `json:"points_file_size"`
	BuiltAt             string            `json:"built_at,omitempty"`
}

// Folder is a resolved, writable cache directory for one recording.
type Folder struct {
	Dir           string
	Fallback      bool
	RecordingPath string
}

// PointsPath returns the path to points.bin inside the cache folder.
func (f Folder) PointsPath() string { return filepath.Join(f.Dir, "points.bin") }

// MetaPath returns the path to meta.json inside the cache folder.
func (f Folder) MetaPath() string { return filepath.Join(f.Dir, "meta.json") }

// MarkersPath returns the path to markers.json inside the cache folder.
func (f Folder) MarkersPath() string { return filepath.Join(f.Dir, "markers.json") }

// SpecDir returns the path to the spectrogram tile cache inside the folder.
func (f Folder) SpecDir() string { return filepath.Join(f.Dir, "spec") }

// Options control how Resolve locates the cache folder.
type Options struct {
	// FallbackDir is used when <recording>.ambix/ is not writable (or when
	// ForceFallback is true).
	FallbackDir string
	// ForceFallback skips the beside-recording location and always uses
	// FallbackDir. Useful when exploring a recording on a volume you do not
	// want to touch at all.
	ForceFallback bool
}

// Resolve locates and prepares a writable cache folder for recordingPath:
// <recording>.ambix/ beside the file when writable, otherwise a unique folder
// inside opts.FallbackDir. Orphan temporary files left by a hard kill are
// swept on open.
func Resolve(recordingPath string, opts Options) (Folder, error) {
	absPath, err := filepath.Abs(recordingPath)
	if err != nil {
		return Folder{}, fmt.Errorf("resolving recording path %s: %w", recordingPath, err)
	}
	var besideErr error
	if !opts.ForceFallback {
		besideDir := absPath + ".ambix"
		err := ensureWritableDir(besideDir)
		if err == nil {
			f := Folder{Dir: besideDir, Fallback: false, RecordingPath: absPath}
			f.SweepTempFiles()
			return f, nil
		}
		besideErr = err
	}
	if strings.TrimSpace(opts.FallbackDir) == "" {
		if besideErr != nil {
			return Folder{}, fmt.Errorf("cache folder beside %s is not writable (%w) and no fallback cache directory is set: set cache.fallback_dir", absPath, besideErr)
		}
		return Folder{}, errors.New("fallback cache was requested, but no fallback cache directory is set: set cache.fallback_dir")
	}
	fbAbs, err := filepath.Abs(opts.FallbackDir)
	if err != nil {
		return Folder{}, fmt.Errorf("resolving fallback cache dir %s: %w", opts.FallbackDir, err)
	}
	fbDir := filepath.Join(fbAbs, fallbackSubdirName(absPath))
	if err := ensureWritableDir(fbDir); err != nil {
		if besideErr != nil {
			return Folder{}, fmt.Errorf("cache folder beside recording failed (%w) and fallback %s is not writable: %w", besideErr, fbDir, err)
		}
		return Folder{}, fmt.Errorf("fallback cache folder %s is not writable: %w", fbDir, err)
	}
	f := Folder{Dir: fbDir, Fallback: true, RecordingPath: absPath}
	f.SweepTempFiles()
	return f, nil
}

// ensureWritableDir ensures dir exists as a directory and accepts file creation.
// If it creates dir and the write probe fails, it removes the empty dir again.
func ensureWritableDir(dir string) error {
	st, statErr := os.Stat(dir)
	created := false
	switch {
	case statErr == nil:
		if !st.IsDir() {
			return fmt.Errorf("%s already exists and is not a directory", dir)
		}
	case errors.Is(statErr, os.ErrNotExist):
		if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // G301: cache folder should be normal user directory permissions
			return err
		}
		created = true
	default:
		return statErr
	}
	probe, err := os.CreateTemp(dir, ".ambix-probe-*")
	if err != nil {
		if created {
			_ = os.Remove(dir)
		}
		return err
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return nil
}

func fallbackSubdirName(absRecordingPath string) string {
	sum := sha256.Sum256([]byte(absRecordingPath))
	hashPrefix := hex.EncodeToString(sum[:8])
	base := filepath.Base(absRecordingPath)
	var clean strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			clean.WriteRune(r)
		default:
			clean.WriteByte('_')
		}
	}
	label := clean.String()
	if label == "" || label == "." || label == ".." {
		label = "recording"
	}
	return hashPrefix + "-" + label + ".ambix"
}

// SweepTempFiles removes orphan *.tmp* files left behind inside the cache
// folder (and spec/ subfolder) by a previous hard kill (Fable R2.6 deferred A4,
// R7.9 C6). It never touches points.bin, meta.json, markers.json, or completed
// spectrogram PNG tiles.
func (f Folder) SweepTempFiles() {
	entries, err := os.ReadDir(f.Dir)
	if err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if strings.HasPrefix(name, "points.bin.tmp") ||
				strings.HasPrefix(name, "meta.json.tmp") ||
				strings.HasPrefix(name, "markers.json.tmp") ||
				strings.HasPrefix(name, ".ambix-probe-") {
				_ = os.Remove(filepath.Join(f.Dir, name))
			}
		}
	}
	specDir := f.SpecDir()
	specEntries, err := os.ReadDir(specDir)
	if err == nil {
		for _, e := range specEntries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if strings.HasPrefix(name, ".spec-") && strings.HasSuffix(name, ".tmp") {
				_ = os.Remove(filepath.Join(specDir, name))
			}
		}
	}
}

// Fingerprint computes the recording's size, modified time, and SHA-256 of the
// first 1 MB and last 1 MB without reading the whole file.
func Fingerprint(path string) (SourceFingerprint, error) {
	f, err := os.Open(path) //nolint:gosec // G304: caller chooses the recording to fingerprint (read-only)
	if err != nil {
		return SourceFingerprint{}, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return SourceFingerprint{}, err
	}
	size := st.Size()
	headLen := min(size, FingerprintBytes)
	headHash, err := hashRange(f, 0, headLen)
	if err != nil {
		return SourceFingerprint{}, fmt.Errorf("hashing start of %s: %w", path, err)
	}
	tailStart := max(int64(0), size-FingerprintBytes)
	tailLen := size - tailStart
	tailHash := headHash
	if tailStart != 0 || tailLen != headLen {
		tailHash, err = hashRange(f, tailStart, tailLen)
		if err != nil {
			return SourceFingerprint{}, fmt.Errorf("hashing end of %s: %w", path, err)
		}
	}
	mt := st.ModTime().UTC()
	return SourceFingerprint{
		Size:            size,
		ModTimeUnixNano: mt.UnixNano(),
		ModTimeRFC3339:  mt.Format(time.RFC3339Nano),
		HeadSHA256:      headHash,
		TailSHA256:      tailHash,
	}, nil
}

func hashRange(r io.ReaderAt, off, n int64) (string, error) {
	h := sha256.New()
	if n > 0 {
		sr := io.NewSectionReader(r, off, n)
		if _, err := io.Copy(h, sr); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// AnalysisProvenance extracts the analysis.* settings and their Ashlar sources
// from loaded for storing in meta.json.
func AnalysisProvenance(loaded config.Loaded) []ParamProvenance {
	var out []ParamProvenance
	for _, s := range loaded.Settings() {
		if strings.HasPrefix(s.Key, "analysis.") {
			out = append(out, ParamProvenance{Key: s.Key, Value: s.Value, From: s.From})
		}
	}
	return out
}

// BuildExpectedMeta constructs the Meta that a fresh analysis would write
// (minus the final point counts and BuiltAt timestamp).
func BuildExpectedMeta(fp SourceFingerprint, info ambi.Info, layout ambi.Layout,
	params ambi.Params, plan ambi.Plan, prov []ParamProvenance, appVersion string,
) Meta {
	if appVersion == "" {
		appVersion = AppVersion
	}
	return Meta{
		MetaVersion: MetaVersion,
		AppVersion:  appVersion,
		Source:      fp,
		Format: FormatMeta{
			SampleRate:    info.SampleRate,
			Channels:      info.Channels,
			BitsPerSample: info.BitsPerSample,
			Float:         info.Float,
			Frames:        info.Frames,
			DataOffset:    info.DataOffset,
			RecMode:       info.RecMode,
			MicPosition:   info.MicPosition,
			Date:          info.Date,
			Time:          info.Time,
			TimeReference: info.TimeReference,
			LayoutID:      layout.ID,
			LayoutFrom:    layout.From,
			LayoutTracks:  slices.Clone(layout.Tracks),
		},
		Analysis: AnalysisMeta{
			Params:     params,
			Plan:       plan,
			LevelMinDB: ambi.PointLevelMinDB,
			Provenance: slices.Clone(prov),
		},
	}
}

// ReadMeta reads meta.json from the cache folder.
func (f Folder) ReadMeta() (Meta, error) {
	b, err := os.ReadFile(f.MetaPath())
	if err != nil {
		return Meta{}, err
	}
	var m Meta
	if err := json.Unmarshal(b, &m); err != nil {
		return Meta{}, fmt.Errorf("decoding %s: %w", f.MetaPath(), err)
	}
	return m, nil
}

// WriteMeta atomically writes meta.json with 0644 permissions, overwriting any
// previous meta.json without touching markers.json or other cache files.
func (f Folder) WriteMeta(m Meta) error {
	if m.BuiltAt == "" {
		m.BuiltAt = time.Now().UTC().Format(time.RFC3339)
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding meta.json: %w", err)
	}
	b = append(b, '\n')
	return writeFileAtomic(f.MetaPath(), "meta.json.tmp*", b)
}

// Check reports whether the cache folder holds a valid, up-to-date points.bin
// matching expected. If not, valid is false and reason explains why a rebuild
// is needed.
func (f Folder) Check(expected Meta) (valid bool, existing Meta, reason string) {
	m, err := f.ReadMeta()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, Meta{}, "no cache yet"
		}
		return false, Meta{}, "meta.json is unreadable or damaged"
	}
	if mismatch := compareMeta(m, expected); mismatch != "" {
		return false, m, mismatch
	}
	count, size, err := ambi.ValidatePointsFile(f.PointsPath())
	if err != nil {
		return false, m, "points.bin is missing or damaged"
	}
	if count != m.PointsCount || size != m.PointsFileSize {
		return false, m, "points.bin does not match meta.json"
	}
	return true, m, ""
}

func compareMeta(have, want Meta) string {
	switch {
	case have.MetaVersion != want.MetaVersion:
		return "cache metadata format changed"
	case have.AppVersion != want.AppVersion:
		return fmt.Sprintf("app version changed (%s -> %s)", have.AppVersion, want.AppVersion)
	case have.Source != want.Source:
		return "recording file changed"
	case !formatEqual(have.Format, want.Format):
		return "recording format or layout changed"
	case have.Analysis.Params != want.Analysis.Params ||
		have.Analysis.Plan != want.Analysis.Plan ||
		have.Analysis.LevelMinDB != want.Analysis.LevelMinDB:
		return "analysis parameters changed"
	default:
		return ""
	}
}

func formatEqual(a, b FormatMeta) bool {
	return a.SampleRate == b.SampleRate &&
		a.Channels == b.Channels &&
		a.BitsPerSample == b.BitsPerSample &&
		a.Float == b.Float &&
		a.Frames == b.Frames &&
		a.DataOffset == b.DataOffset &&
		a.LayoutID == b.LayoutID &&
		slices.Equal(a.LayoutTracks, b.LayoutTracks)
}

// RemoveMeta deletes meta.json if present so a crash between committing a new
// points.bin and writing the new meta.json cannot pair old metadata with new
// points (Fable R5.5 C1).
func (f Folder) RemoveMeta() error {
	if err := os.Remove(f.MetaPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing stale meta.json: %w", err)
	}
	return nil
}

func writeFileAtomic(path, pattern string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), pattern)
	if err != nil {
		return fmt.Errorf("creating temp file for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return fmt.Errorf("setting permissions on %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("syncing %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("closing %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("replacing %s: %w", path, err)
	}
	return nil
}
