package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mattjoyce/ashlar"
	"github.com/mattjoyce/ashlar/yamlconfig"
)

// setLayer turns --set section.key=value flags into explicit overrides, the
// top layer. The value takes the type of the key's default.
func setLayer(sets []string, known map[ashlar.Pointer]ashlar.Kind) ([]yamlconfig.Override, error) {
	out := make([]yamlconfig.Override, 0, len(sets))
	for _, s := range sets {
		key, raw, ok := strings.Cut(s, "=")
		if !ok {
			return nil, fmt.Errorf("--set %q: write it as section.key=value, such as analysis.snr_db=12", s)
		}
		ptr := ashlar.NewPointer(strings.Split(strings.TrimSpace(key), ".")...)
		kind, ok := known[ptr]
		if !ok {
			return nil, fmt.Errorf("--set %q: %s is not a setting. Settings: %s", s, key, keyList(known))
		}
		v, err := setValue(kind, strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("--set %q: %w", s, err)
		}
		out = append(out, yamlconfig.ExplicitSetting(ptr, "--set "+s, v))
	}
	return out, nil
}

func setValue(kind ashlar.Kind, raw string) (ashlar.Value, error) {
	switch kind {
	case ashlar.KindBool:
		switch raw {
		case "true":
			return ashlar.BoolValue(true, ashlar.Provenance{}), nil
		case "false":
			return ashlar.BoolValue(false, ashlar.Provenance{}), nil
		}
		return ashlar.Value{}, fmt.Errorf("%q is not true or false", raw)
	case ashlar.KindNumber:
		v, err := ashlar.NumberValue(raw, ashlar.Provenance{})
		if err != nil {
			return ashlar.Value{}, fmt.Errorf("%q is not a number", raw)
		}
		return v, nil
	default:
		return ashlar.StringValue(raw, ashlar.Provenance{}), nil
	}
}

// Key is how a pointer is written on the command line: analysis.snr_db.
func Key(ptr ashlar.Pointer) string {
	toks, _ := ptr.Tokens()
	return strings.Join(toks, ".")
}

func keyList(known map[ashlar.Pointer]ashlar.Kind) string {
	keys := make([]string, 0, len(known))
	for p := range known {
		keys = append(keys, Key(p))
	}
	slices.Sort(keys)
	return strings.Join(keys, ", ")
}
