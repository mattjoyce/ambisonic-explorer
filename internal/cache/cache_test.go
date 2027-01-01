package cache_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/cache"
	"github.com/mattjoyce/ambisonic-explorer/internal/config"
)

const fixtureWAV = "../../fixtures/circles_pack2_797s_25s.wav"

func copyFixture(t *testing.T, dir, name string) string {
	t.Helper()
	src, err := os.ReadFile(fixtureWAV)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, name)
	if err := os.WriteFile(dst, src, 0o644); err != nil {
		t.Fatal(err)
	}
	return dst
}

func buildCacheEntry(t *testing.T, folder cache.Folder, recPath string, params ambi.Params, appVer string) cache.Meta {
	t.Helper()
	r, err := ambi.Open(recPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	info := r.Info()
	layout, err := info.Layout()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := ambi.PlanAnalysis(r, layout, params)
	if err != nil {
		t.Fatal(err)
	}
	fp, err := cache.Fingerprint(recPath)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(t.Context(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	w, err := ambi.CreatePoints(folder.PointsPath())
	if err != nil {
		t.Fatal(err)
	}
	var lowConf uint64
	err = ambi.Stream(t.Context(), r, layout, params, 2, func(chunk []ambi.Point) error {
		for _, p := range chunk {
			if p.LowConfidence() {
				lowConf++
			}
		}
		return w.Write(chunk)
	})
	if err != nil {
		w.Abort()
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	count, size, err := ambi.ValidatePointsFile(folder.PointsPath())
	if err != nil {
		t.Fatal(err)
	}
	m := cache.BuildExpectedMeta(fp, info, layout, params, plan, cache.AnalysisProvenance(loaded), appVer)
	m.PointsCount = count
	m.PointsLowConfidence = lowConf
	m.PointsClipped = w.Clipped()
	m.PointsFileSize = size
	if err := folder.WriteMeta(m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCacheLifecycleAndMarkersSurviveRebuild(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rec := copyFixture(t, dir, "sample.wav")

	folder, err := cache.Resolve(rec, cache.Options{FallbackDir: filepath.Join(dir, "fb")})
	if err != nil {
		t.Fatal(err)
	}
	if folder.Fallback {
		t.Fatalf("expected beside-recording cache, got fallback %s", folder.Dir)
	}
	if folder.Dir != rec+".ambix" {
		t.Fatalf("dir = %s, want %s", folder.Dir, rec+".ambix")
	}

	// Save user markers before any build.
	az := -60.0
	wantMarkers := cache.MarkersData{
		Version:  cache.MarkersVersion,
		Settings: cache.FileSettings{ClockStart: "06:24:34", LayoutID: "h3vr-a-upright", SwapFrontBack: true},
		Markers:  []cache.Marker{{ID: "m1", TimeS: 14.2, Label: "Overhead pass", AzDeg: &az}},
	}
	if err := folder.SaveMarkers(wantMarkers); err != nil {
		t.Fatal(err)
	}

	params := ambi.DefaultParams(48000)
	meta1 := buildCacheEntry(t, folder, rec, params, cache.AppVersion)

	ok, gotMeta, reason := folder.Check(meta1)
	if !ok {
		t.Fatalf("expected cache hit, got miss: %s", reason)
	}
	if gotMeta.PointsCount != 1801 || len(gotMeta.Analysis.Provenance) == 0 {
		t.Fatalf("unexpected meta: count=%d prov=%d", gotMeta.PointsCount, len(gotMeta.Analysis.Provenance))
	}

	// Changing an analysis parameter invalidates the cache.
	params2 := params
	params2.FHi = 5600
	expected2 := meta1
	expected2.Analysis.Params = params2
	if ok, _, reason := folder.Check(expected2); ok || !strings.Contains(reason, "analysis parameters") {
		t.Fatalf("param change: ok=%v reason=%q", ok, reason)
	}

	// Rebuilding with params2 overwrites points.bin & meta.json without touching markers.json.
	meta2 := buildCacheEntry(t, folder, rec, params2, cache.AppVersion)
	if ok, _, reason := folder.Check(meta2); !ok {
		t.Fatalf("expected cache hit after rebuild, got: %s", reason)
	}
	if meta2.PointsCount != 1791 {
		t.Fatalf("rebuilt count = %d, want 1791", meta2.PointsCount)
	}
	gotMarkers, err := folder.LoadMarkers()
	if err != nil {
		t.Fatal(err)
	}
	if gotMarkers.Settings.ClockStart != "06:24:34" || !gotMarkers.Settings.SwapFrontBack ||
		len(gotMarkers.Markers) != 1 || gotMarkers.Markers[0].Label != "Overhead pass" {
		t.Fatalf("markers damaged after rebuild: %+v", gotMarkers)
	}

	// App version mismatch invalidates.
	expectedVer := meta2
	expectedVer.AppVersion = "9.9.9"
	if ok, _, reason := folder.Check(expectedVer); ok || !strings.Contains(reason, "app version") {
		t.Fatalf("version change: ok=%v reason=%q", ok, reason)
	}

	// Corrupting points.bin invalidates.
	if err := os.WriteFile(folder.PointsPath(), []byte("corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ok, _, reason := folder.Check(meta2); ok || !strings.Contains(reason, "points.bin") {
		t.Fatalf("corrupt points.bin: ok=%v reason=%q", ok, reason)
	}
}

func TestCacheFallsBackWhenRecordingDirReadOnly(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX directory chmod semantics")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores chmod 0555")
	}
	root := t.TempDir()
	roDir := filepath.Join(root, "ro")
	if err := os.MkdirAll(roDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := copyFixture(t, roDir, "rec.wav")
	if err := os.Chmod(roDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o755) })

	fb := filepath.Join(root, "user-cache")
	folder, err := cache.Resolve(rec, cache.Options{FallbackDir: fb})
	if err != nil {
		t.Fatal(err)
	}
	if !folder.Fallback {
		t.Fatalf("expected fallback for read-only dir, got beside: %s", folder.Dir)
	}
	if !strings.HasPrefix(folder.Dir, fb+string(os.PathSeparator)) {
		t.Fatalf("fallback dir %s not under %s", folder.Dir, fb)
	}
	m := buildCacheEntry(t, folder, rec, ambi.DefaultParams(48000), cache.AppVersion)
	if ok, _, reason := folder.Check(m); !ok {
		t.Fatalf("fallback cache check failed: %s", reason)
	}
}

func TestCacheFallsBackWhenBesidePathIsAFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	rec := copyFixture(t, root, "rec.wav")
	sentinel := []byte("do not touch my file")
	if err := os.WriteFile(rec+".ambix", sentinel, 0o644); err != nil {
		t.Fatal(err)
	}
	fb := filepath.Join(root, "fb")
	folder, err := cache.Resolve(rec, cache.Options{FallbackDir: fb})
	if err != nil {
		t.Fatal(err)
	}
	if !folder.Fallback {
		t.Fatalf("expected fallback when beside path is a file")
	}
	got, err := os.ReadFile(rec + ".ambix")
	if err != nil || !bytes.Equal(got, sentinel) {
		t.Fatalf("existing file at beside path was modified: %q (%v)", got, err)
	}
}

func TestSweepTempFilesPreservesUserData(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	rec := copyFixture(t, root, "rec.wav")
	beside := rec + ".ambix"
	if err := os.MkdirAll(beside, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"points.bin.tmp111", "meta.json.tmp222", "markers.json.tmp333", ".ambix-probe-999"} {
		if err := os.WriteFile(filepath.Join(beside, name), []byte("junk"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(beside, "markers.json"), []byte(`{"version":1,"markers":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	folder, err := cache.Resolve(rec, cache.Options{FallbackDir: filepath.Join(root, "fb")})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(folder.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "markers.json" {
		t.Fatalf("expected only markers.json after sweep, got %v", entries)
	}
}

func TestFingerprintHeadTailAndModTime(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "big.bin")
	// 2.5 MB file so head 1 MB and tail 1 MB are disjoint.
	buf := make([]byte, 2*cache.FingerprintBytes+cache.FingerprintBytes/2)
	buf[0] = 1
	buf[len(buf)-1] = 2
	if err := os.WriteFile(p, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	fp1, err := cache.Fingerprint(p)
	if err != nil {
		t.Fatal(err)
	}
	if fp1.HeadSHA256 == fp1.TailSHA256 {
		t.Fatalf("expected distinct head and tail hashes on 2.5 MB file")
	}

	// Change a byte in the tail while keeping size & mtime identical.
	origTime := time.Unix(0, fp1.ModTimeUnixNano)
	buf[len(buf)-1] = 99
	if err := os.WriteFile(p, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, origTime, origTime); err != nil {
		t.Fatal(err)
	}
	fp2, err := cache.Fingerprint(p)
	if err != nil {
		t.Fatal(err)
	}
	if fp2.HeadSHA256 != fp1.HeadSHA256 || fp2.TailSHA256 == fp1.TailSHA256 {
		t.Fatalf("tail change not detected: fp1=%+v fp2=%+v", fp1, fp2)
	}
}

func TestCorruptMarkersBackedUpBeforeSave(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	rec := copyFixture(t, root, "rec.wav")
	folder, err := cache.Resolve(rec, cache.Options{FallbackDir: filepath.Join(root, "fb")})
	if err != nil {
		t.Fatal(err)
	}
	corrupt := []byte(`{"version":1,"settings":{"clock_start":"06:24:34",},}`)
	if err := os.WriteFile(folder.MarkersPath(), corrupt, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.LoadMarkers(); err == nil {
		t.Fatal("expected error loading corrupt markers.json")
	}

	replacement := cache.MarkersData{
		Version:  cache.MarkersVersion,
		Settings: cache.FileSettings{ClockStart: "07:00:00"},
		Markers:  []cache.Marker{{ID: "m1", TimeS: 1.0, Label: "new"}},
	}
	if err := folder.SaveMarkers(replacement); err != nil {
		t.Fatalf("SaveMarkers over corrupt file failed: %v", err)
	}
	matches, err := filepath.Glob(folder.MarkersPath() + ".corrupt-*")
	if err != nil || len(matches) != 1 {
		t.Fatalf("expected 1 corrupt backup file, got %v (err=%v)", matches, err)
	}
	backedUp, err := os.ReadFile(matches[0])
	if err != nil || !bytes.Equal(backedUp, corrupt) {
		t.Fatalf("backup content mismatch: got %q, want %q", backedUp, corrupt)
	}
}

func TestNewerMarkersVersionRefusedOnSave(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	rec := copyFixture(t, root, "rec.wav")
	folder, err := cache.Resolve(rec, cache.Options{FallbackDir: filepath.Join(root, "fb")})
	if err != nil {
		t.Fatal(err)
	}
	newer := []byte(`{"version":7,"settings":{"clock_start":"06:24:34","future_setting":true},"markers":[{"id":"m1","time_s":10,"label":"x","colour":"red"}]}`)
	if err := os.WriteFile(folder.MarkersPath(), newer, 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := folder.LoadMarkers()
	if !errors.Is(err, cache.ErrNewerMarkersVersion) {
		t.Fatalf("expected ErrNewerMarkersVersion, got %v", err)
	}
	if loaded.Settings.ClockStart != "06:24:34" || len(loaded.Markers) != 1 {
		t.Fatalf("expected readable fields preserved on newer-version load: %+v", loaded)
	}

	err = folder.SaveMarkers(cache.MarkersData{Version: 1, Markers: []cache.Marker{}})
	if !errors.Is(err, cache.ErrNewerMarkersVersion) {
		t.Fatalf("expected ErrNewerMarkersVersion on SaveMarkers, got %v", err)
	}
	still, err := os.ReadFile(folder.MarkersPath())
	if err != nil || !bytes.Equal(still, newer) {
		t.Fatalf("newer markers.json was modified: %q", still)
	}
}

func TestValidateMarkersRejectsBadDomainValues(t *testing.T) {
	t.Parallel()
	badHeading := 99999.0
	badEndBefore := 5.0
	badEndEqual := 10.0
	badEndHuge := 1e300
	cases := []struct {
		name string
		data cache.MarkersData
	}{
		{"newer version", cache.MarkersData{Version: 99}},
		{"bad clock", cache.MarkersData{Version: 1, Settings: cache.FileSettings{ClockStart: "banana"}}},
		{"bad heading", cache.MarkersData{Version: 1, Settings: cache.FileSettings{HeadingDeg: &badHeading}}},
		{"unknown layout", cache.MarkersData{Version: 1, Settings: cache.FileSettings{LayoutID: "no-such-layout"}}},
		{"empty id", cache.MarkersData{Version: 1, Markers: []cache.Marker{{ID: " ", TimeS: 1}}}},
		{"dup id", cache.MarkersData{Version: 1, Markers: []cache.Marker{{ID: "a", TimeS: 1}, {ID: "a", TimeS: 2}}}},
		{"huge time", cache.MarkersData{Version: 1, Markers: []cache.Marker{{ID: "a", TimeS: 1e300}}}},
		{"end before start", cache.MarkersData{Version: 1, Markers: []cache.Marker{{ID: "a", TimeS: 10, EndTimeS: &badEndBefore}}}},
		{"end equal start", cache.MarkersData{Version: 1, Markers: []cache.Marker{{ID: "a", TimeS: 10, EndTimeS: &badEndEqual}}}},
		{"huge end time", cache.MarkersData{Version: 1, Markers: []cache.Marker{{ID: "a", TimeS: 10, EndTimeS: &badEndHuge}}}},
	}
	for _, tc := range cases {
		if err := cache.ValidateMarkers(tc.data); err == nil {
			t.Errorf("%s: expected validation error, got nil", tc.name)
		}
	}

	validEnd := 18.5
	validSpan := cache.MarkersData{
		Version: cache.MarkersVersion,
		Markers: []cache.Marker{{ID: "span-1", TimeS: 12.25, EndTimeS: &validEnd, Label: "Circling run"}},
	}
	if err := cache.ValidateMarkers(validSpan); err != nil {
		t.Fatalf("expected valid span marker to pass, got %v", err)
	}
}

func TestForceFallbackWithoutFallbackDirGivesCleanError(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	rec := copyFixture(t, root, "rec.wav")
	_, err := cache.Resolve(rec, cache.Options{ForceFallback: true})
	if err == nil {
		t.Fatal("expected error when ForceFallback=true and FallbackDir is empty")
	}
	if strings.Contains(err.Error(), "%!w") || strings.Contains(err.Error(), "<nil>") {
		t.Fatalf("malformed error string: %v", err)
	}
}
