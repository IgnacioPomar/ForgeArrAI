package main

import (
	"testing"

	"dor/internal/identity"
	"dor/pkg/contracts"
)

func TestAttachTarget(t *testing.T) {
	free := identity.InstanceState{InstanceFile: identity.InstanceFile{InstanceID: "i-free"}}
	live := identity.InstanceState{InstanceFile: identity.InstanceFile{InstanceID: "i-live"}, Locked: true, Holder: &identity.LockHolder{RunnerID: "r-live"}}

	cases := []struct {
		name     string
		insts    []identity.InstanceState
		explicit string
		want     contracts.AbsorbRunnerRequest
		fails    bool
	}{
		{"the only live runner", []identity.InstanceState{free, live}, "", contracts.AbsorbRunnerRequest{RunnerID: "r-live"}, false},
		{"the only instance", []identity.InstanceState{free}, "", contracts.AbsorbRunnerRequest{InstanceID: "i-free"}, false},
		{"explicit", []identity.InstanceState{free, live}, "I-FREE", contracts.AbsorbRunnerRequest{InstanceID: "i-free"}, false},
		{"explicit unknown", nil, "I-Other", contracts.AbsorbRunnerRequest{InstanceID: "i-other"}, false},
		{"none", nil, "", contracts.AbsorbRunnerRequest{}, true},
		{"ambiguous", []identity.InstanceState{free, {InstanceFile: identity.InstanceFile{InstanceID: "i-2"}}}, "", contracts.AbsorbRunnerRequest{}, true},
	}
	for _, c := range cases {
		got, err := attachTarget(c.insts, c.explicit)
		if (err != nil) != c.fails || got != c.want {
			t.Errorf("%s: got %+v, %v", c.name, got, err)
		}
	}
}
