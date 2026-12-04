package main

import (
	"testing"

	"lanmessenger/internal/clientcore"
)

func entry(id, name string) clientcore.RosterEntry {
	return clientcore.RosterEntry{Peer: clientcore.Peer{DeviceID: id, DisplayName: name}}
}

func TestPeopleOnOneMachineAreGroupedAndBracketed(t *testing.T) {
	g := &guiApp{machines: map[string]string{"b": "m1", "c": "m1", "d": "m1", "x": "m2"}}
	in := []clientcore.RosterEntry{entry("b", "Bea"), entry("a", "Al"), entry("c", "Cy"), entry("x", "Xi"), entry("d", "Di")}
	out := g.groupByMachine(in)
	var ids []string
	for _, e := range out {
		ids = append(ids, e.DeviceID)
	}
	if got := ids; len(got) != 5 || got[0] != "b" || got[1] != "c" || got[2] != "d" || got[3] != "a" || got[4] != "x" {
		t.Fatalf("order = %v, want the m1 group b c d together, then a, x", got)
	}
	if g.groupMark("b") != "┏ " || g.groupMark("c") != "┣ " || g.groupMark("d") != "┗ " {
		t.Fatalf("marks = %q %q %q", g.groupMark("b"), g.groupMark("c"), g.groupMark("d"))
	}
	if g.groupMark("a") != "" || g.groupMark("x") != "" {
		t.Fatal("people on their own must not get a bracket")
	}
}
