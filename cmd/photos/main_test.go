package main

import (
	"archive/tar"
	"bytes"
	"strings"
	"testing"
)

func bundle(t *testing.T, files map[string]string) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for name, body := range files {
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &b
}

func TestReadChecksTheListAgainstTheFiles(t *testing.T) {
	want, files, err := read(bundle(t, map[string]string{
		"photos.json": `{"Nova": [{"file": "a.jpg", "alt": "Nova"}]}`, "a.jpg": "x",
	}))
	if err != nil || len(want["Nova"]) != 1 || string(files["a.jpg"]) != "x" {
		t.Fatalf("got %v %v %v", want, files, err)
	}
	for name, c := range map[string]struct {
		files map[string]string
		err   string
	}{
		"no list":      {map[string]string{"a.jpg": "x"}, "photos.json"},
		"empty list":   {map[string]string{"photos.json": `{}`}, "no products"},
		"no photos":    {map[string]string{"photos.json": `{"Nova": []}`}, "list 1 to"},
		"missing file": {map[string]string{"photos.json": `{"Nova": [{"file": "b.jpg"}]}`}, "not in the tar"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := read(bundle(t, c.files)); err == nil || !strings.Contains(err.Error(), c.err) {
				t.Fatalf("got %v, want %q", err, c.err)
			}
		})
	}
}
