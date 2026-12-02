package main

import "testing"

func TestParseReleaseNotes(t *testing.T) {
	md := "# Changelog\n\n" +
		"## Unreleased\n\n> ignored\n\n" +
		"## 1.2.0 — 2026-01-02\n\n> Added `thing`\n\n- detail one\n\n" +
		"## 1.1.0 — 2026-01-01\n\n- first bullet summary\n- second bullet\n"
	notes := parseReleaseNotes(md)
	if len(notes) != 2 {
		t.Fatalf("notes = %+v", notes)
	}
	if notes[0].Version != "1.2.0" || notes[0].Summary != "Added thing" {
		t.Fatalf("notes[0] = %+v", notes[0])
	}
	if notes[1].Version != "1.1.0" || notes[1].Summary != "first bullet summary" {
		t.Fatalf("notes[1] = %+v", notes[1])
	}
}

func TestComposeReleaseDescription(t *testing.T) {
	notes := []releaseNote{
		{Version: "1.2.0", Summary: "newest"},
		{Version: "1.1.0", Summary: "older"},
	}
	if got, want := composeReleaseDescription(notes, ""), "v1.2.0 newest<br>v1.1.0 older"; got != want {
		t.Fatalf("description = %q, want %q", got, want)
	}
	if got, want := composeReleaseDescription(notes, " manual "), "manual<br>v1.2.0 newest<br>v1.1.0 older"; got != want {
		t.Fatalf("description with extra = %q, want %q", got, want)
	}
}
