package wire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestSecretIsRedacted(t *testing.T) {
	s := NewSecret("HIDDEN")
	r := Runner{Name: "a", JIT: s}
	var out bytes.Buffer
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		fmt.Fprintf(&out, verb, s)
		fmt.Fprintf(&out, verb, &s)
		fmt.Fprintf(&out, verb, r)
		fmt.Fprintf(&out, verb, struct{ hidden Secret }{s})
	}
	for _, h := range []slog.Handler{slog.NewTextHandler(&out, nil), slog.NewJSONHandler(&out, nil)} {
		slog.New(h).Info("x", "secret", s, "runner", r)
	}
	marshalled, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	out.Write(marshalled)
	for _, leak := range []string{"HIDDEN", "48494444454e"} {
		if strings.Contains(out.String(), leak) {
			t.Fatal("secret written:", out.String())
		}
	}

	line, err := r.Line()
	if err != nil {
		t.Fatal(err)
	}
	if string(line) != `{"type":"runner","name":"a","jit":"HIDDEN"}` {
		t.Fatal("wrong runner line")
	}
}
