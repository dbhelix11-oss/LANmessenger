package main

import (
	"encoding/json"
	"os"
	"path/filepath"

	"lanmessenger/internal/proto"
)

// Which people share a machine is learned from the relay's admin report, which is only available while admin mode is
// unlocked. The ids are remembered on disk (they are anonymous hashes), so the grouping in the contact list stays after
// admin mode locks again and after a restart.

func (g *guiApp) machinesPath() string { return filepath.Join(g.cfg.Dir(), "machines.json") }

// rememberMachines merges the machine ids of a fresh admin report into the remembered ones.
func (g *guiApp) rememberMachines(reps map[string]proto.DeviceReport) {
	g.adminMu.Lock()
	if g.machines == nil {
		g.machines = map[string]string{}
		if b, err := os.ReadFile(g.machinesPath()); err == nil {
			_ = json.Unmarshal(b, &g.machines)
		}
	}
	changed := false
	for id, r := range reps {
		if r.Machine != "" && g.machines[id] != r.Machine {
			g.machines[id] = r.Machine
			changed = true
		}
	}
	snapshot := map[string]string{}
	for k, v := range g.machines {
		snapshot[k] = v
	}
	g.adminMu.Unlock()
	if changed {
		if b, err := json.Marshal(snapshot); err == nil {
			_ = os.WriteFile(g.machinesPath(), b, 0o600)
		}
	}
}

// machineFor returns the machine id remembered for a person ("" when not known). Call with adminMu NOT held.
func (g *guiApp) machineFor(deviceID string) string {
	g.adminMu.Lock()
	defer g.adminMu.Unlock()
	if r, ok := g.adminInfo[deviceID]; ok && r.Machine != "" {
		return r.Machine
	}
	if g.machines == nil {
		g.machines = map[string]string{}
		if b, err := os.ReadFile(g.machinesPath()); err == nil {
			_ = json.Unmarshal(b, &g.machines)
		}
	}
	return g.machines[deviceID]
}
