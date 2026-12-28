package cache

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// MarkersVersion is the schema version of markers.json.
const MarkersVersion = 1

// FileSettings are per-recording user settings persisted in markers.json.
// They are user data and are never deleted when points.bin is rebuilt.
type FileSettings struct {
	LayoutID      string   `json:"layout_id,omitempty"`
	ClockStart    string   `json:"clock_start,omitempty"` // HH:MM:SS real-world start time
	HeadingDeg    *float64 `json:"heading_deg,omitempty"` // degrees clockwise from North
	SwapFrontBack bool     `json:"swap_front_back,omitempty"`
}

// Marker is one user-annotated moment on the recording.
type Marker struct {
	ID    string   `json:"id"`
	TimeS float64  `json:"time_s"`
	Label string   `json:"label"`
	Note  string   `json:"note,omitempty"`
	AzDeg *float64 `json:"az_deg,omitempty"`
	ElDeg *float64 `json:"el_deg,omitempty"`
	FLoHz *float64 `json:"f_lo_hz,omitempty"`
	FHiHz *float64 `json:"f_hi_hz,omitempty"`
}

// MarkersData is the JSON document stored in <cache>/markers.json.
type MarkersData struct {
	Version  int          `json:"version"`
	Settings FileSettings `json:"settings"`
	Markers  []Marker     `json:"markers"`
}

// LoadMarkers reads markers.json from the cache folder. If the file does not
// exist yet, it returns an empty MarkersData with Version = MarkersVersion.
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
	if d.Version == 0 {
		d.Version = MarkersVersion
	}
	if d.Markers == nil {
		d.Markers = []Marker{}
	}
	return d, nil
}

// SaveMarkers atomically writes markers.json with 0644 permissions.
func (f Folder) SaveMarkers(d MarkersData) error {
	if d.Version == 0 {
		d.Version = MarkersVersion
	}
	if d.Markers == nil {
		d.Markers = []Marker{}
	}
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding markers.json: %w", err)
	}
	b = append(b, '\n')
	return writeFileAtomic(f.MarkersPath(), "markers.json.tmp*", b)
}
