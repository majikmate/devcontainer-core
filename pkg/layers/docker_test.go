// SPDX-License-Identifier: MIT
// © 2026 Hannes Stauss (scalarion@nimblescape.com)
// Licensed under the MIT License. See LICENSE in the repository root for details.

package layers

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/majikmate/devcontainer-core/pkg/devcontainer"
	"github.com/majikmate/devcontainer-core/pkg/layer"
)

func TestPrimaryFingerprints(t *testing.T) {
	// "gpg --show-keys --with-colons" of the key of Docker (with one subkey)
	colons := `pub:-:4096:1:8D81803C0EBFCD88:1487788586:::-:::escaESCA::::::23::0:
fpr:::::::::9DC858229FC7DD38854AE2D88D81803C0EBFCD88:
uid:-::::1487792064::B50C6A3598EE2C27B34302761B93B277BF674C93::Docker Release (CE deb) <docker@docker.com>::::::::::0:
sub:-:4096:1:7EA0A9C3F273FCD8:1487788586::::::s::::::23:
fpr:::::::::D3306A018370199E527AE7997EA0A9C3F273FCD8:
`
	got := primaryFingerprints(colons)
	if len(got) != 1 || got[0] != dockerKeyFingerprint {
		t.Fatalf("got %q, want [%s]", got, dockerKeyFingerprint)
	}
	two := colons + strings.Replace(colons, "9DC8", "0000", 1)
	if got := primaryFingerprints(two); len(got) != 2 {
		t.Fatalf("got %q for two keys, want two fingerprints", got)
	}
}

func TestHasCapability(t *testing.T) {
	status := func(bnd string) string {
		return "Name:\tdevcon\nCapEff:\t0000000000000000\nCapBnd:\t" + bnd + "\nSeccomp:\t0\n"
	}
	tests := []struct {
		status string
		want   bool
	}{
		{status("000001ffffffffff"), true},  // privileged
		{status("000001fffeffffff"), true},  // privileged, an engine without CAP_SYS_RESOURCE
		{status("00000000a80425fb"), false}, // the default set of Docker
		{status("not hex"), false},
		{"Name:\tdevcon\n", false},
	}
	for _, tt := range tests {
		if got := hasCapability(tt.status, capSysAdmin); got != tt.want {
			t.Errorf("hasCapability(%q) = %v, want %v", tt.status, got, tt.want)
		}
	}
}

func TestProcessNameState(t *testing.T) {
	tests := []struct {
		stat, name, state string
		ok                bool
	}{
		{"14 (dockerd) S 1 14 14 0 -1 4194560 2633", "dockerd", "S", true},
		{"14 (dockerd) Z 1 14 14 0 -1 4227332 2633", "dockerd", "Z", true},
		{"20 (a (b) c) R 1 20", "a (b) c", "R", true},
		{"20 dockerd S", "", "", false},
		{"20 (dockerd)", "", "", false},
	}
	for _, tt := range tests {
		name, state, ok := processNameState(tt.stat)
		if name != tt.name || state != tt.state || ok != tt.ok {
			t.Errorf("processNameState(%q) = %q, %q, %v, want %q, %q, %v", tt.stat, name, state, ok, tt.name, tt.state, tt.ok)
		}
	}
}

func TestCgroupV2Group(t *testing.T) {
	tests := map[string]string{
		"0::/\n":                              "/",
		"0::/init\n":                          "/init",
		"0::/system.slice/docker-abc.scope\n": "/system.slice/docker-abc.scope",
		"12:memory:/docker/abc\n1:name=systemd:/": "",
	}
	for in, want := range tests {
		if got := cgroupV2Group(in); got != want {
			t.Errorf("cgroupV2Group(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSubtreeControl(t *testing.T) {
	if got := subtreeControl("cpuset cpu io memory hugetlb pids rdma misc\n"); got != "+cpuset +cpu +io +memory +hugetlb +pids +rdma +misc" {
		t.Errorf("got %q", got)
	}
	if got := subtreeControl("\n"); got != "" {
		t.Errorf("got %q for no controllers, want empty", got)
	}
}

func TestUpstreamVersion(t *testing.T) {
	tests := map[string]string{
		"5:29.1.3-1~debian.13~trixie": "29.1.3",
		"2.2.1-1~debian.13~trixie":    "2.2.1",
		"0.30.1":                      "0.30.1",
	}
	for in, want := range tests {
		if got := upstreamVersion(in); got != want {
			t.Errorf("upstreamVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

// The label asks for a volume for the data of the engine, but not for
// privileged mode: only the configurations that use Docker ask for it.
func TestDockerLabelEntry(t *testing.T) {
	l, err := layer.Get("docker")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(l.Entry())
	if err != nil {
		t.Fatal(err)
	}
	entries, err := devcontainer.Parse("[" + string(data) + "]")
	if err != nil {
		t.Fatal(err)
	}
	if targets := devcontainer.VolumeTargets(entries); len(targets) != 1 || targets[0] != dockerDataRoot {
		t.Errorf("volume targets %q, want [%s]", targets, dockerDataRoot)
	}
	if _, ok := entries[0]["privileged"]; ok {
		t.Errorf("the label entry asks for privileged mode: %s", data)
	}
	if l.Start == nil || l.PrivilegedTest == nil {
		t.Errorf("the layer has no start step or no privileged test")
	}
}
