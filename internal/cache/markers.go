package cache

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
)

// MarkersVersion is the schema version of markers.json.
const MarkersVersion = 1

// ErrNewerMarkersVersion reports that markers.json on disk was written by a
// newer version of ambix and will not be overwritten to avoid dropping unknown
// fields (Fable R5.5 S3).
var ErrNewerMarkersVersion = errors.New("markers.json has a newer schema version")

// FileSettings are per-recording user settings persisted in markers.json.
// They are user data and are never deleted when points.bin is rebuilt.
type FileSettings struct {
	LayoutID      string   `json:"layout_id,omitempty"`
	ClockStart    string   `json:"clock_start,omitempty"` // HH:MM:SS real-world start time
	HeadingDeg    *float64 `json:"heading_deg,omitempty"` // degrees clockwise from North
	SwapFrontBack bool     `json:"swap_front_back,omitempty"`
}

// Marker is one user-annotated moment or time span on the recording.
type Marker struct {
	ID       string   `json:"id"`
	TimeS    float64  `json:"time_s"`
	EndTimeS *float64 `json:"end_time_s,omitempty"`
	Label    string   `json:"label"`
	Note     string   `json:"note,omitempty"`
	AzDeg    *float64 `json:"az_deg,omitempty"`
	ElDeg    *float64 `json:"el_deg,omitempty"`
	FLoHz    *float64 `json:"f_lo_hz,omitempty"`
	FHiHz    *float64 `json:"f_hi_hz,omitempty"`
}

// MarkersData is the JSON document stored in <cache>/markers.json.
type MarkersData struct {
	Version  int          `json:"version"`
	Settings FileSettings `json:"settings"`
	Markers  []Marker     `json:"markers"`
}

// ValidateMarkers checks that d obeys ambix's domain rules before persisting
// (Fable R5.5 S3/S4).
func ValidateMarkers(d MarkersData) error {
	if d.Version < 0 || d.Version > MarkersVersion {
		return fmt.Errorf("%w (%d > %d): upgrade ambix before saving markers", ErrNewerMarkersVersion, d.Version, MarkersVersion)
	}
	if err := validateSettings(d.Settings); err != nil {
		return err
	}
	return validateMarkerList(d.Markers)
}

func validateSettings(s FileSettings) error {
	if s.LayoutID != "" {
		if _, err := ambi.LayoutByID(s.LayoutID); err != nil {
			return fmt.Errorf("settings.layout_id: %w", err)
		}
	}
	if s.ClockStart != "" {
		if err := validateClockHMS(s.ClockStart); err != nil {
			return fmt.Errorf("settings.clock_start %q: %w", s.ClockStart, err)
		}
	}
	if s.HeadingDeg != nil {
		h := *s.HeadingDeg
		if math.IsNaN(h) || math.IsInf(h, 0) || h < -360 || h > 360 {
			return fmt.Errorf("settings.heading_deg must be between -360 and 360 degrees, got %v", h)
		}
	}
	return nil
}

func validateClockHMS(s string) error {
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return errors.New("must be HH:MM:SS (24-hour clock)")
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil || h < 0 || h > 23 || len(parts[0]) != 2 {
		return errors.New("hours must be 00 to 23")
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil || m < 0 || m > 59 || len(parts[1]) != 2 {
		return errors.New("minutes must be 00 to 59")
	}
	sec, err := strconv.ParseFloat(parts[2], 64)
	if err != nil || math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 || sec >= 60 {
		return errors.New("seconds must be 00 to 59.999")
	}
	return nil
}

func validateMarkerList(markers []Marker) error {
	seen := make(map[string]struct{}, len(markers))
	for i, mk := range markers {
		id := strings.TrimSpace(mk.ID)
		if id == "" {
			return fmt.Errorf("markers[%d].id must not be empty", i)
		}
		if _, dup := seen[id]; dup {
			return fmt.Errorf("markers[%d].id %q is duplicated; each marker needs a unique id", i, id)
		}
		seen[id] = struct{}{}
		if err := validateMarkerFields(i, mk); err != nil {
			return err
		}
	}
	return nil
}

func validateMarkerFields(i int, mk Marker) error {
	if math.IsNaN(mk.TimeS) || math.IsInf(mk.TimeS, 0) || mk.TimeS < 0 || mk.TimeS > 1e8 {
		return fmt.Errorf("markers[%d].time_s must be a non-negative finite number of seconds", i)
	}
	if mk.EndTimeS != nil {
		end := *mk.EndTimeS
		if math.IsNaN(end) || math.IsInf(end, 0) || end < 0 || end > 1e8 {
			return fmt.Errorf("markers[%d].end_time_s must be a non-negative finite number of seconds", i)
		}
		if end <= mk.TimeS {
			return fmt.Errorf("markers[%d] time span %.2f..%.2f s must have end_time_s > time_s", i, mk.TimeS, end)
		}
	}
	if mk.AzDeg != nil && (math.IsNaN(*mk.AzDeg) || math.IsInf(*mk.AzDeg, 0) || *mk.AzDeg < -360 || *mk.AzDeg > 360) {
		return fmt.Errorf("markers[%d].az_deg must be between -360 and 360 degrees", i)
	}
	if mk.ElDeg != nil && (math.IsNaN(*mk.ElDeg) || math.IsInf(*mk.ElDeg, 0) || *mk.ElDeg < -90 || *mk.ElDeg > 90) {
		return fmt.Errorf("markers[%d].el_deg must be between -90 and 90 degrees", i)
	}
	if mk.FLoHz != nil && (math.IsNaN(*mk.FLoHz) || math.IsInf(*mk.FLoHz, 0) || *mk.FLoHz <= 0 || *mk.FLoHz > 1e6) {
		return fmt.Errorf("markers[%d].f_lo_hz must be a positive frequency in Hz", i)
	}
	if mk.FHiHz != nil && (math.IsNaN(*mk.FHiHz) || math.IsInf(*mk.FHiHz, 0) || *mk.FHiHz <= 0 || *mk.FHiHz > 1e6) {
		return fmt.Errorf("markers[%d].f_hi_hz must be a positive frequency in Hz", i)
	}
	if mk.FLoHz != nil && mk.FHiHz != nil && *mk.FLoHz > *mk.FHiHz {
		return fmt.Errorf("markers[%d] pitch range %.1f..%.1f Hz is backwards", i, *mk.FLoHz, *mk.FHiHz)
	}
	return nil
}

// LoadMarkers reads markers.json from the cache folder. If the file does not
// exist yet, it returns an empty MarkersData with Version = MarkersVersion.
// If markers.json has a newer schema version than MarkersVersion, it returns
// the decoded fields along with ErrNewerMarkersVersion so callers know the
// file is read-only.
func (f Folder) LoadMarkers() (MarkersData, error) {
	b, err := os.ReadFile(f.MarkersPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return MarkersData{Version: MarkersVersion, Markers: []Marker{}}, nil
		}
		return MarkersData{}, fmt.Errorf("reading %s: %w", f.MarkersPath(), err)
	}
	var d MarkersData
	if err := json.Unmarshal(b, &d); err != nil {
		return MarkersData{}, fmt.Errorf("decoding %s: %w", f.MarkersPath(), err)
	}
	if d.Markers == nil {
		d.Markers = []Marker{}
	}
	if d.Version > MarkersVersion {
		return d, fmt.Errorf("%w (%d > %d): leaving %s read-only", ErrNewerMarkersVersion, d.Version, MarkersVersion, f.MarkersPath())
	}
	if d.Version == 0 {
		d.Version = MarkersVersion
	}
	return d, nil
}

// checkExistingMarkersBeforeWrite inspects markers.json on disk before a write.
// If it has a newer schema version (> MarkersVersion), saving is refused so
// unknown fields from a newer ambix are never dropped (S3). If it is corrupt
// (unreadable JSON), it is renamed to markers.json.corrupt-<timestamp> so user
// data is never lost (M2).
func (f Folder) checkExistingMarkersBeforeWrite() (string, error) {
	path := f.MarkersPath()
	b, err := os.ReadFile(path) //nolint:gosec // G304: path is inside resolved cache folder
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("checking existing %s: %w", path, err)
	}
	var header struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(b, &header); err != nil {
		backup, berr := backupCorruptFile(path)
		if berr != nil {
			return "", fmt.Errorf("could not back up corrupt %s before saving: %w", path, berr)
		}
		return backup, nil
	}
	if header.Version > MarkersVersion {
		return "", fmt.Errorf("%w (%d > %d): refusing to overwrite %s", ErrNewerMarkersVersion, header.Version, MarkersVersion, path)
	}
	return "", nil
}

func backupCorruptFile(path string) (string, error) {
	stamp := time.Now().UTC().Format("20060102-150405")
	for i := range 100 {
		dst := fmt.Sprintf("%s.corrupt-%s", path, stamp)
		if i > 0 {
			dst = fmt.Sprintf("%s.corrupt-%s-%d", path, stamp, i)
		}
		if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
			if err := os.Rename(path, dst); err != nil {
				return "", err
			}
			return dst, nil
		}
	}
	return "", fmt.Errorf("too many corrupt backups beside %s", path)
}

// SaveMarkers validates d and atomically writes markers.json with 0644
// permissions. If markers.json on disk has a newer schema version, SaveMarkers
// refuses to overwrite it. If markers.json on disk is corrupt JSON, it is
// backed up to markers.json.corrupt-<timestamp> before writing.
func (f Folder) SaveMarkers(d MarkersData) error {
	if d.Version == 0 {
		d.Version = MarkersVersion
	}
	if d.Markers == nil {
		d.Markers = []Marker{}
	}
	if err := ValidateMarkers(d); err != nil {
		return err
	}
	if _, err := f.checkExistingMarkersBeforeWrite(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding markers.json: %w", err)
	}
	b = append(b, '\n')
	return writeFileAtomic(f.MarkersPath(), "markers.json.tmp*", b)
}
