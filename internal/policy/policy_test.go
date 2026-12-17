package policy

import (
	"errors"
	"testing"
)

func TestCheck(t *testing.T) {
	cases := []struct {
		name    string
		pol     Policy
		screen  string
		write   bool
		confirm bool
		want    error
	}{
		{"read user ok", Policy{User: Read}, "user", false, false, nil},
		{"write user read denied", Policy{User: Read}, "user", true, true, ErrDenied},
		{"write user confirm without flag", Policy{User: Confirm}, "user", true, false, ErrConfirm},
		{"write user confirm with flag", Policy{User: Confirm}, "user", true, true, nil},
		{"write user full", Policy{User: Full}, "user", true, false, nil},
		{"agent full write", Policy{Agent: Full}, "agent", true, false, nil},
		{"agent read denied", Policy{Agent: Read}, "agent", true, true, ErrDenied},
		{"agent read read ok", Policy{Agent: Read}, "agent", false, false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.pol.Check(tc.screen, tc.write, tc.confirm)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("got %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}
