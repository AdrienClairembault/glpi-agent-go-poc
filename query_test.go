package main

import (
	"math"
	"strings"
	"testing"

	"glpi-agent-go/internal/store"
)

func TestEncodeRows(t *testing.T) {
	res := &store.Result{
		Columns: []string{"zeta", "alpha", "name", "name", "name_2"},
		Rows: [][]any{
			{int64(1), "a\"b", nil, 2.5, "x"},
			{math.Inf(1), "", "é", int64(-3), nil},
		},
	}
	got, err := encodeRows(res)
	if err != nil {
		t.Fatal(err)
	}
	// Column order kept; duplicate "name" renamed, skipping the existing name_2.
	want := `[{"zeta":1,"alpha":"a\"b","name":null,"name_3":2.5,"name_2":"x"},` +
		`{"zeta":"+Inf","alpha":"","name":"é","name_3":-3,"name_2":null}]`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	empty, err := encodeRows(&store.Result{Columns: []string{"a"}, Rows: [][]any{}})
	if err != nil || string(empty) != "[]" {
		t.Errorf("empty = %s, %v", empty, err)
	}
}

func TestTruncateUTF8(t *testing.T) {
	if got := truncateUTF8("abc", 5); got != "abc" {
		t.Errorf("short: %q", got)
	}
	// "é" is 2 bytes: cutting in the middle must drop it.
	if got := truncateUTF8("aé", 2); got != "a" {
		t.Errorf("split rune: %q", got)
	}
	if got := truncateUTF8(strings.Repeat("x", 10), 4); got != "xxxx" {
		t.Errorf("long: %q", got)
	}
}
