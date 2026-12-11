// Package config is ambix's runtime configuration: its keys, defaults and
// domain checks. Ashlar composes the layers (built-in defaults, the user's
// config file, AMBIX_ environment variables, --set flags) and keeps where
// each value came from; this package owns which keys exist and what values
// make sense.
package config

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mattjoyce/ashlar"
	"github.com/mattjoyce/ashlar/yamlconfig"
)

//go:embed defaults.yaml
var defaultsYAML []byte

// EnvPrefix starts every environment variable ambix reads.
const EnvPrefix = "AMBIX"

// Config is the effective configuration.
type Config struct {
	Analysis Analysis `yaml:"analysis"`
	Tracker  Tracker  `yaml:"tracker"`
	Audio    Audio    `yaml:"audio"`
	Server   Server   `yaml:"server"`
	Cache    Cache    `yaml:"cache"`
}

// Analysis is the direction-finding settings (SPEC.md 5.3).
type Analysis struct {
	FLoHz         float64 `yaml:"f_lo_hz"`
	FHiHz         float64 `yaml:"f_hi_hz"`
	SNRdB         float64 `yaml:"snr_db"`
	MinDirect     float64 `yaml:"min_direct"`
	Top           int     `yaml:"top"`
	FrameRateHz   float64 `yaml:"frame_rate_hz"`
	FFTSizeAt48k  int     `yaml:"fft_size_at_48k"`
	Median        string  `yaml:"median"`
	MedianStride  int     `yaml:"median_stride"`
	MedianWindowS float64 `yaml:"median_window_s"`
}

// Tracker is the tone tracker's settings (SPEC.md 5.4).
type Tracker struct {
	F0LoHz    float64 `yaml:"f0_lo_hz"`
	F0HiHz    float64 `yaml:"f0_hi_hz"`
	ExcludeHz string  `yaml:"exclude_hz"`
	Threshold float64 `yaml:"threshold"`
	MinDirect float64 `yaml:"min_direct"`
}

// Audio is the listening settings (SPEC.md 5.6).
type Audio struct {
	HighpassHz         float64 `yaml:"highpass_hz"`
	AutoGainPercentile float64 `yaml:"auto_gain_percentile"`
	LimitDBFS          float64 `yaml:"limit_dbfs"`
}

// Server is the local web server's settings. The address is not one: ambix
// binds 127.0.0.1 only.
type Server struct {
	Port        int  `yaml:"port"`
	OpenBrowser bool `yaml:"open_browser"`
}

// Cache is where analysis results are kept.
type Cache struct {
	FallbackDir string `yaml:"fallback_dir"`
}

// Options say where the layers above the defaults come from. The caller
// passes the process's environment and paths, so nothing here reads
// process state.
type Options struct {
	// File is the config file. Empty means no file.
	File string
	// FileRequired makes a missing File an error. Set it when the user named
	// the file; leave it unset for the default location.
	FileRequired bool
	// Environ is the environment as KEY=value strings (os.Environ()).
	Environ []string
	// Sets are --set flags, each "section.key=value", applied in order.
	Sets []string
	// CacheDir fills cache.fallback_dir's default (os.UserCacheDir()/ambix).
	CacheDir string
}

// Loaded is a configuration and the record of where each value came from.
type Loaded struct {
	Config   Config
	Resolved yamlconfig.Resolved
	File     string // the config file read, or "" if none was
	Looked   string // the config file looked for, read or not
}

// Load composes the layers, decodes them into a Config and checks it. It
// fails on anything it cannot use: a key that does not exist, a value of the
// wrong type or out of range, an AMBIX_ variable that names no setting.
func Load(ctx context.Context, opts Options) (Loaded, error) {
	defs, known, err := defaults(opts.CacheDir)
	if err != nil {
		return Loaded{}, err
	}
	env, err := envLayer(opts.Environ, known)
	if err != nil {
		return Loaded{}, err
	}
	explicit, err := setLayer(opts.Sets, known)
	if err != nil {
		return Loaded{}, err
	}
	frags, file, err := fileLayer(ctx, opts)
	if err != nil {
		return Loaded{}, err
	}
	res, err := yamlconfig.ResolveFragments(ctx, frags, yamlconfig.ResolveOptions{
		Defaults: defs, Policy: yamlconfig.DefaultCompositionPolicy(), Env: env, Explicit: explicit,
	})
	if err != nil {
		return Loaded{}, fmt.Errorf("configuration%s: %w. Run 'ambix config' to see every key and its value",
			inFile(file), err)
	}
	if err := checkKinds(res, known, file); err != nil {
		return Loaded{}, err
	}
	var c Config
	if err := res.DecodeStrict(&c); err != nil {
		return Loaded{}, fmt.Errorf("configuration%s: %w. Run 'ambix config' to see every key and its value",
			inFile(file), err)
	}
	if err := c.Check(); err != nil {
		return Loaded{}, err
	}
	return Loaded{Config: c, Resolved: res, File: file, Looked: opts.File}, nil
}

func inFile(file string) string {
	if file == "" {
		return ""
	}
	return " (file " + file + ")"
}

// defaults returns the built-in layer, one override per key, and the keys.
// Each leaf is rebuilt without the embedded file's positions, so provenance
// says "default", not a line of a file the user cannot see.
func defaults(cacheDir string) ([]yamlconfig.Override, map[ashlar.Pointer]ashlar.Kind, error) {
	root, err := yamlconfig.Read("built-in defaults", defaultsYAML)
	if err != nil {
		return nil, nil, fmt.Errorf("built-in defaults: %w", err)
	}
	known := map[ashlar.Pointer]ashlar.Kind{}
	var out []yamlconfig.Override
	var walk func(ashlar.Value, ashlar.Pointer) error
	walk = func(v ashlar.Value, ptr ashlar.Pointer) error {
		if v.Kind() == ashlar.KindObject {
			for _, m := range v.Members() {
				if err := walk(m.Value, ptr.Child(m.Key)); err != nil {
					return err
				}
			}
			return nil
		}
		fresh, err := bare(v, ptr, cacheDir)
		if err != nil {
			return err
		}
		known[ptr] = v.Kind()
		out = append(out, yamlconfig.DefaultSetting(ptr, "built-in", fresh))
		return nil
	}
	return out, known, walk(root, ashlar.RootPointer)
}

var fallbackDirPtr = ashlar.NewPointer("cache", "fallback_dir")

// bare copies a scalar without its provenance.
func bare(v ashlar.Value, ptr ashlar.Pointer, cacheDir string) (ashlar.Value, error) {
	switch v.Kind() {
	case ashlar.KindBool:
		b, _ := v.Bool()
		return ashlar.BoolValue(b, ashlar.Provenance{}), nil
	case ashlar.KindNumber:
		lex, _ := v.NumberLexeme()
		return ashlar.NumberValue(string(lex), ashlar.Provenance{})
	case ashlar.KindString:
		s, _ := v.StringVal()
		if ptr == fallbackDirPtr && s == "" {
			s = cacheDir
		}
		return ashlar.StringValue(s, ashlar.Provenance{}), nil
	default:
		return ashlar.Value{}, fmt.Errorf("built-in default %s is a %v: only scalars are settings", ptr, v.Kind())
	}
}

// envName is the variable that sets ptr: /analysis/snr_db is AMBIX_ANALYSIS_SNR_DB.
func envName(ptr ashlar.Pointer) string {
	toks, _ := ptr.Tokens()
	return EnvPrefix + "_" + strings.ToUpper(strings.Join(toks, "_"))
}

// envLayer binds every key to its variable, and refuses an AMBIX_ variable
// that names no key: a misspelt variable would otherwise be ignored.
func envLayer(environ []string, known map[ashlar.Pointer]ashlar.Kind) (yamlconfig.EnvBinding, error) {
	vars := map[string]string{}
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok {
			vars[k] = v
		}
	}
	bind := map[ashlar.Pointer]string{}
	names := map[string]bool{}
	for ptr := range known {
		bind[ptr] = envName(ptr)
		names[envName(ptr)] = true
	}
	var unknown []string
	for k := range vars {
		if strings.HasPrefix(k, EnvPrefix+"_") && !names[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return yamlconfig.EnvBinding{}, fmt.Errorf("environment variable %s names no setting: unset it, or "+
			"run 'ambix config' to see the settings (each is AMBIX_SECTION_KEY)", strings.Join(unknown, ", "))
	}
	lookup := func(k string) (string, bool) { v, ok := vars[k]; return v, ok }
	return yamlconfig.EnvBinding{Bindings: bind, Lookup: lookup}, nil
}

// fileLayer reads the config file, if there is one.
func fileLayer(ctx context.Context, opts Options) ([]yamlconfig.Fragment, string, error) {
	if opts.File == "" {
		return nil, "", nil
	}
	abs, err := filepath.Abs(opts.File)
	if err != nil {
		return nil, "", err
	}
	if _, err := os.Stat(abs); err != nil {
		if errors.Is(err, os.ErrNotExist) && !opts.FileRequired {
			return nil, "", nil
		}
		return nil, "", fmt.Errorf("config file %s: %w", abs, err)
	}
	frags, err := yamlconfig.LoadIncludeGraph(ctx, os.DirFS(filepath.Dir(abs)), filepath.Base(abs), yamlconfig.IncludeOptions{})
	if err != nil {
		return nil, "", fmt.Errorf("config file %s: %w", abs, err)
	}
	return frags, abs, nil
}

// checkKinds refuses a setting whose value is not the kind its default is.
// Decoding would turn null into 0 or false without a word (Astra's R1
// review), and a value the user gave must not silently become another.
func checkKinds(res yamlconfig.Resolved, known map[ashlar.Pointer]ashlar.Kind, file string) error {
	var errs []error
	for ptr, kind := range known {
		v := res.Root().At(ptr)
		if v.Kind() != kind {
			errs = append(errs, fmt.Errorf("%s is %v (from %s): give it a %v, or remove it to use the default",
				Key(ptr), v.Kind(), v.Provenance().Effective, kind))
		}
	}
	if len(errs) > 0 {
		slices.SortFunc(errs, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
		return fmt.Errorf("configuration%s: %w", inFile(file), errors.Join(errs...))
	}
	return nil
}
