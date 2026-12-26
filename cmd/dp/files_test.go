package main

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChetanThapliyal/dirty-pages/internal/wire"
)

func putFile(t *testing.T, name, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// tarOf holds one file, with whatever name.
func tarOf(t *testing.T, name string, kind byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	h := &tar.Header{Typeflag: kind, Name: name, Mode: 0o4777}
	if kind == tar.TypeReg {
		h.Size = 1
	} else {
		h.Linkname = "/etc/passwd"
	}
	if err := w.WriteHeader(h); err != nil {
		t.Fatal(err)
	}
	if kind == tar.TypeReg {
		_, _ = w.Write([]byte("x"))
	}
	_ = w.Close()
	return b.Bytes()
}

func TestFilesComeBack(t *testing.T) {
	t.Chdir(t.TempDir())
	secret := filepath.Join(t.TempDir(), "secret")
	putFile(t, secret, "s", 0o600)
	putFile(t, "reports/a.xml", "a", 0o644)
	putFile(t, "reports/b.txt", "b", 0o644)
	putFile(t, "out/deep/run.sh", strings.Repeat("c", 100_000), 0o755)
	if err := os.Symlink(secret, "out/link"); err != nil {
		t.Fatal(err)
	}
	var sent, notes bytes.Buffer
	if err := pack([]string{"reports/*.xml", "./out", "out/deep", "none/*"}, &sent, &notes); err != nil {
		t.Fatal(err)
	}
	if s := notes.String(); !strings.Contains(s, "out/link is not a plain file") || !strings.Contains(s, "no file matches none/*") {
		t.Errorf("notes: %q", s)
	}
	n, err := unpack(&sent, "back/1")
	if n != 2 || err != nil {
		t.Fatalf("%d files, %v", n, err)
	}
	if got, _ := os.ReadFile("back/1/out/deep/run.sh"); len(got) != 100_000 {
		t.Errorf("run.sh has %d bytes", len(got))
	}
	if info, err := os.Stat("back/1/out/deep/run.sh"); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("run.sh: %v %v", info, err)
	}
	if _, err := os.Stat("back/1/reports/a.xml"); err != nil {
		t.Error(err)
	}
}

func TestPackStaysInside(t *testing.T) {
	outside := t.TempDir()
	putFile(t, filepath.Join(outside, "secret"), "s", 0o600)
	t.Chdir(t.TempDir())
	if err := os.Symlink(outside, "way-out"); err != nil {
		t.Fatal(err)
	}
	for _, pattern := range []string{"way-out/secret", "way-out/*", "../*"} {
		var sent, notes bytes.Buffer
		_ = pack([]string{pattern}, &sent, &notes)
		if bytes.Contains(sent.Bytes(), []byte("secret")) {
			t.Errorf("%s got out", pattern)
		}
	}
}

func TestUnpackTrustsNothing(t *testing.T) {
	t.Chdir(t.TempDir())
	for name, b := range map[string][]byte{
		"up":       tarOf(t, "../evil", tar.TypeReg),
		"absolute": tarOf(t, "/tmp/dp-evil", tar.TypeReg),
		"link":     tarOf(t, "evil", tar.TypeSymlink),
	} {
		if _, err := unpack(bytes.NewReader(b), "in/"+name); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if _, err := os.Lstat("in/evil"); err == nil {
		t.Error("a file got out of its folder")
	}
	if _, err := unpack(bytes.NewReader(tarOf(t, "ok", tar.TypeReg)), "in/mode"); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat("in/mode/ok"); info.Mode() != 0o755 {
		t.Errorf("mode %v", info.Mode())
	}
}

func TestSplitWithFiles(t *testing.T) {
	t.Chdir(t.TempDir())
	good := tarOf(t, "r/a.xml", tar.TypeReg)
	run := func(args []string, data map[int][]byte) (wire.Split, result) {
		w := newWorld(t)
		done := w.split(nil, append(args, "--files", "r/*.xml", "--", "true")...)
		var got wire.Split
		w.read(&got)
		w.send(wire.Event{Type: "started", ID: got.ID})
		for copy := 1; copy <= 2; copy++ {
			for b := data[copy]; len(b) > 0; b = b[min(700, len(b)):] {
				w.send(wire.Event{Type: "files", ID: got.ID, Copy: copy, Data: b[:min(700, len(b))]})
			}
			w.send(wire.Event{Type: "copy_done", ID: got.ID, Copy: copy, Outcome: "passed"})
		}
		w.send(wire.Event{Type: "split_done", ID: got.ID, Outcome: "passed"})
		return got, <-done
	}
	got, r := run(nil, map[int][]byte{1: good, 2: good})
	if len(got.Files) != 1 || got.Files[0] != "r/*.xml" {
		t.Errorf("asked for %v", got.Files)
	}
	if r.code != 0 || !strings.Contains(r.out, "copy 2 passed after 0.0 s; files in dp-files/2: 1\n") {
		t.Errorf("%d %q", r.code, r.out)
	}
	if _, err := os.Stat("dp-files/1/r/a.xml"); err != nil {
		t.Error(err)
	}
	// The first 1024 bytes are the whole file, without the end of the tar.
	for name, b := range map[string][]byte{"cut": good[:1024], "cut-in-a-file": good[:600], "none": nil} {
		if _, r := run([]string{"--into", name}, map[int][]byte{1: good, 2: b}); r.code != 1 || !strings.Contains(r.out, "copy 2 passed after 0.0 s, but its files did not arrive") || !strings.Contains(r.out, "1 of 2 copies passed") {
			t.Errorf("%s: %d %q", name, r.code, r.out)
		}
	}
	w := newWorld(t)
	if r := <-w.split(nil, "--files", "r", "--", "true"); r.code != 3 || !strings.Contains(r.err, "dp-files/1 exists already") {
		t.Errorf("a second split: %d %q", r.code, r.err)
	}
	for _, bad := range []string{"/etc/passwd", "../x", "[", ""} {
		if r := <-w.split(nil, "--files", bad, "--", "true"); r.code != 2 {
			t.Errorf("%q: %d", bad, r.code)
		}
	}
}
