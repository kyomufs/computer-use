package policy

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestLeaseGrantValidation(t *testing.T) {
	m := NewLeaseManager()
	cases := []struct {
		name    string
		screen  string
		window  string
		actions []string
		ttl     time.Duration
	}{
		{"bad screen", "desktop", "0x1", []string{"type"}, time.Second},
		{"empty screen", "", "0x1", []string{"type"}, time.Second},
		{"empty window", "user", "  ", []string{"type"}, time.Second},
		{"no actions", "user", "0x1", nil, time.Second},
		{"empty actions", "user", "0x1", []string{}, time.Second},
		{"unknown action", "user", "0x1", []string{"screenshot"}, time.Second},
		{"bad action mix", "user", "0x1", []string{"type", "launch_nuke"}, time.Second},
		{"ttl too small", "user", "0x1", []string{"type"}, 500 * time.Millisecond},
		{"ttl too big", "user", "0x1", []string{"type"}, MaxLeaseTTL + time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := m.Grant(tc.screen, tc.window, tc.actions, tc.ttl)
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("got %v, want INVALID_ARGUMENT", err)
			}
			if !strings.Contains(err.Error(), "INVALID_ARGUMENT") {
				t.Fatalf("error text without code: %v", err)
			}
		})
	}
	var nilMgr *LeaseManager
	if _, err := nilMgr.Grant("user", "0x1", []string{"type"}, 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil manager: got %v, want INVALID_ARGUMENT", err)
	}
}

func TestLeaseGrantDefaultsNormalizeAndJSON(t *testing.T) {
	now := time.Date(2026, 12, 25, 1, 0, 0, 0, time.UTC)
	m := NewLeaseManager()
	m.now = func() time.Time { return now }
	l, err := m.Grant("agent", "0xabc", []string{"focus_window", "type", "type", "launch"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(l.ID, "lease-") || l.ID == "" {
		t.Fatalf("bad lease id %q", l.ID)
	}
	if l.Screen != "agent" || l.WindowID != "0xabc" || l.TTLSeconds != 60 {
		t.Fatalf("bad lease metadata: %+v", l)
	}
	wantActions := []string{"focus", "type", "launch"}
	if strings.Join(l.Actions, ",") != strings.Join(wantActions, ",") {
		t.Fatalf("actions=%v, want %v (normalize+dedup)", l.Actions, wantActions)
	}
	wantExp := now.Add(DefaultLeaseTTL).Format(time.RFC3339Nano)
	if l.ExpiresAt != wantExp {
		t.Fatalf("expires_at=%q, want %q", l.ExpiresAt, wantExp)
	}
	raw, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"lease_id", "screen", "window_id", "actions", "ttl_sec", "expires_at"} {
		if _, ok := obj[key]; !ok {
			t.Fatalf("json missing %q: %s", key, raw)
		}
	}
	if _, ok := obj["expiresAt"]; ok {
		t.Fatalf("unexported expiry leaked: %s", raw)
	}
	// Возвращённая копия не разделяет слайс с менеджером.
	l.Actions[0] = "click"
	if got, ok := m.active(l.ID); !ok || got.Actions[0] != "focus" {
		t.Fatalf("mutating returned lease changed manager state: %+v ok=%v", got, ok)
	}
	if _, err := m.Grant("user", "*", []string{"type"}, MaxLeaseTTL); err != nil {
		t.Fatalf("max TTL must be accepted: %v", err)
	}
	if _, err := m.Grant("user", "*", []string{"type"}, MinLeaseTTL); err != nil {
		t.Fatalf("min TTL must be accepted: %v", err)
	}
}

func TestLeaseRevokeAndExpiry(t *testing.T) {
	now := time.Date(2026, 12, 25, 1, 0, 0, 0, time.UTC)
	m := NewLeaseManager()
	m.now = func() time.Time { return now }
	l1, err := m.Grant("user", "0x1", []string{"type"}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	l2, err := m.Grant("user", "0x1", []string{"key"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if l1.ID == l2.ID {
		t.Fatalf("lease ids must be unique: %q", l1.ID)
	}
	if !m.Revoke(l1.ID) {
		t.Fatal("first revoke must return true")
	}
	if m.Revoke(l1.ID) {
		t.Fatal("second revoke must return false")
	}
	if m.Revoke("lease-unknown") {
		t.Fatal("unknown revoke must return false")
	}
	if _, ok := m.active(l1.ID); ok {
		t.Fatal("revoked lease must not be active")
	}
	// l2 действует до истечения; ровно в expires_at — уже нет.
	now = now.Add(time.Second)
	if _, ok := m.active(l2.ID); ok {
		t.Fatal("lease must expire at expires_at boundary")
	}
	if m.Revoke(l2.ID) {
		t.Fatal("expired lease revoke must return false")
	}
	// Истёкшие записи чистятся при следующем Grant.
	l3, _ := m.Grant("user", "0x1", []string{"type"}, 0)
	if _, ok := m.leases[l2.ID]; ok {
		t.Fatal("expired lease should be pruned by Grant")
	}
	if _, ok := m.active(l3.ID); !ok {
		t.Fatal("fresh lease must be active")
	}
}

func TestPolicyCheckWithLeases(t *testing.T) {
	now := time.Date(2026, 12, 25, 1, 0, 0, 0, time.UTC)
	m := NewLeaseManager()
	m.now = func() time.Time { return now }
	pol := Policy{User: Confirm, Agent: Full, Leases: m}
	win, err := m.Grant("user", "0xabc", []string{"type", "focus_window", "key"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := m.Grant("user", "*", []string{"type", "click"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	agentLease, err := m.Grant("agent", "0xabc", []string{"type"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	use := func(id, win, action string) LeaseUse {
		return LeaseUse{LeaseID: id, WindowID: win, Action: action}
	}
	cases := []struct {
		name    string
		pol     Policy
		screen  string
		confirm bool
		use     LeaseUse
		want    error
	}{
		{"no lease no confirm", pol, "user", false, LeaseUse{}, ErrConfirm},
		{"empty lease id", pol, "user", false, use("", "0xabc", "type"), ErrConfirm},
		{"unknown lease", pol, "user", false, use("lease-nope", "0xabc", "type"), ErrConfirm},
		{"valid matching lease", pol, "user", false, use(win.ID, "0xabc", "type"), nil},
		{"valid focus_window alias", pol, "user", false, use(win.ID, "0xabc", "focus_window"), nil},
		{"window case insensitive", pol, "user", false, use(win.ID, "0XABC", "type"), nil},
		{"wrong window", pol, "user", false, use(win.ID, "0xdef", "type"), ErrDenied},
		{"empty window for window lease", pol, "user", false, use(win.ID, "", "type"), ErrDenied},
		{"wrong action", pol, "user", false, use(win.ID, "0xabc", "click"), ErrDenied},
		{"unknown action", pol, "user", false, use(win.ID, "0xabc", "screenshot"), ErrDenied},
		{"wrong screen", pol, "user", false, use(agentLease.ID, "0xabc", "type"), ErrDenied},
		{"session any window", pol, "user", false, use(sess.ID, "0xdef", "type"), nil},
		{"session empty window", pol, "user", false, use(sess.ID, "", "click"), nil},
		{"session wrong action", pol, "user", false, use(sess.ID, "0xdef", "key"), ErrDenied},
		{"confirm still works", pol, "user", true, LeaseUse{}, nil},
		{"confirm works with revoked lease", pol, "user", true, use(win.ID, "0xabc", "type"), nil},
		{"agent full ignores lease", pol, "agent", false, LeaseUse{}, nil},
		{"agent confirm needs lease", Policy{User: Confirm, Agent: Confirm, Leases: m}, "agent", false, use(agentLease.ID, "0xabc", "type"), nil},
		{"read beats valid lease", Policy{User: Read, Agent: Full, Leases: m}, "user", false, use(win.ID, "0xabc", "type"), ErrDenied},
		{"read beats confirm", Policy{User: Read, Agent: Full, Leases: m}, "user", true, LeaseUse{}, ErrDenied},
		{"read beats session lease", Policy{User: Read, Agent: Full, Leases: m}, "user", false, use(sess.ID, "", "type"), ErrDenied},
		{"nil lease manager unknown", Policy{User: Confirm}, "user", false, use(win.ID, "0xabc", "type"), ErrConfirm},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.pol.Check(tc.screen, true, tc.confirm, tc.use)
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
	// Отзыв и истечение возвращают CONFIRM_REQUIRED.
	if !m.Revoke(win.ID) {
		t.Fatal("revoke should succeed")
	}
	if err := pol.Check("user", true, false, use(win.ID, "0xabc", "type")); !errors.Is(err, ErrConfirm) {
		t.Fatalf("after revoke: got %v, want CONFIRM_REQUIRED", err)
	}
	now = now.Add(time.Minute)
	if err := pol.Check("user", true, false, use(sess.ID, "0xdef", "type")); !errors.Is(err, ErrConfirm) {
		t.Fatalf("after expiry: got %v, want CONFIRM_REQUIRED", err)
	}
}
