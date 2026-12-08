package config

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mattjoyce/ashlar"
)

// Setting is one effective value and where it came from.
type Setting struct {
	Key   string // analysis.snr_db
	Value string // as it would be written in the config file
	From  string // "default", "file /path:3", "env AMBIX_...", "--set ..."
	Chain string // Ashlar's full account, with every value it overrode
}

// Settings lists every effective value with its source, in the order of
// defaults.yaml.
func (l Loaded) Settings() []Setting {
	fields := l.Resolved.ExplainAll()
	out := make([]Setting, 0, len(fields))
	for _, f := range fields {
		out = append(out, Setting{
			Key:   Key(f.Pointer),
			Value: show(l.Resolved.Root().At(f.Pointer)),
			From:  l.from(f.Provenance.Effective),
			Chain: f.Explanation,
		})
	}
	return out
}

func (l Loaded) from(o ashlar.Origin) string {
	switch o.Kind {
	case ashlar.OriginDefault:
		return "default"
	case ashlar.OriginEnv:
		return "env " + o.Name
	case ashlar.OriginExplicit:
		return o.Name
	case ashlar.OriginFile:
		// Source is relative to the config file's folder; an included file
		// names itself.
		return fmt.Sprintf("file %s:%d", filepath.Join(filepath.Dir(l.File), o.Span.Source), o.Span.Start.Line)
	default:
		return o.String()
	}
}

func show(v ashlar.Value) string {
	switch v.Kind() {
	case ashlar.KindBool:
		b, _ := v.Bool()
		return fmt.Sprint(b)
	case ashlar.KindNumber:
		lex, _ := v.NumberLexeme()
		return string(lex)
	case ashlar.KindString:
		s, _ := v.StringVal()
		return fmt.Sprintf("%q", s)
	default:
		return v.Kind().String()
	}
}

// Report is the text 'ambix config' prints.
func (l Loaded) Report() string {
	var b strings.Builder
	switch {
	case l.File != "":
		fmt.Fprintf(&b, "config file: %s\n\n", l.File)
	case l.Looked != "":
		fmt.Fprintf(&b, "config file: none at %s\n\n", l.Looked)
	default:
		b.WriteString("config file: none\n\n")
	}
	ss := l.Settings()
	kw, vw := 0, 0
	for _, s := range ss {
		kw, vw = max(kw, len(s.Key)), max(vw, len(s.Value))
	}
	for _, s := range ss {
		fmt.Fprintf(&b, "%-*s  %-*s  %s\n", kw, s.Key, vw, s.Value, s.From)
	}
	return b.String()
}
