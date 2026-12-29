package config

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestProfileDHCPJSON(t *testing.T) {
	for _, dhcp := range []bool{false, true} {
		t.Run(map[bool]string{false: "static", true: "dhcp"}[dhcp], func(t *testing.T) {
			want := Profile{
				Name: "office", DHCP: dhcp, IPv4: "10.10.0.2",
				Peers: []string{"tcp://main.example:11010", "udp://backup.example:11010"},
			}
			data, err := json.Marshal(want)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(data, &fields); err != nil {
				t.Fatal(err)
			}
			if value, present := fields["dhcp"]; present != dhcp || (dhcp && string(value) != "true") {
				t.Fatalf("unexpected DHCP JSON field in %s", data)
			}
			var got Profile
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("roundtrip = %#v, want %#v", got, want)
			}
		})
	}
}

func TestProfileLegacyJSONDefaultsToStatic(t *testing.T) {
	var profile Profile
	if err := json.Unmarshal([]byte(`{"name":"legacy","ipv4":"10.10.0.2","peers":["tcp://main.example:11010"]}`), &profile); err != nil {
		t.Fatal(err)
	}
	if profile.DHCP || profile.IPv4 != "10.10.0.2" || !reflect.DeepEqual(profile.Peers, []string{"tcp://main.example:11010"}) {
		t.Fatalf("unexpected legacy profile: %#v", profile)
	}
}

func TestStoreUpsertDHCPIPv4Conflicts(t *testing.T) {
	for _, tc := range []struct {
		name         string
		existingDHCP bool
		incomingDHCP bool
		wantConflict bool
	}{
		{name: "static-static", wantConflict: true},
		{name: "static-dhcp", incomingDHCP: true},
		{name: "dhcp-static", existingDHCP: true},
		{name: "dhcp-dhcp", existingDHCP: true, incomingDHCP: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewStore(t.TempDir())
			existing := Profile{Name: "existing", IPv4: "10.10.0.2", DHCP: tc.existingDHCP}
			incoming := Profile{Name: "incoming", IPv4: existing.IPv4, DHCP: tc.incomingDHCP}
			if err := store.Upsert(existing); err != nil {
				t.Fatal(err)
			}
			err := store.Upsert(incoming)
			if tc.wantConflict {
				if err == nil || !strings.Contains(err.Error(), "IPv4") {
					t.Fatalf("expected IPv4 conflict, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			profiles, err := store.Load()
			if err != nil {
				t.Fatal(err)
			}
			if len(profiles) != 2 {
				t.Fatalf("loaded %d profiles, want 2", len(profiles))
			}
			for i, want := range []Profile{existing, incoming} {
				if profiles[i].IPv4 != want.IPv4 || profiles[i].DHCP != want.DHCP {
					t.Fatalf("retained IP/DHCP = %#v, want IPv4 %q, DHCP %v", profiles[i], want.IPv4, want.DHCP)
				}
			}
		})
	}
}

func TestStoreUpsertDHCPToggle(t *testing.T) {
	store := NewStore(t.TempDir())
	profile := Profile{Name: "office", IPv4: "10.10.0.2"}
	for _, dhcp := range []bool{false, true, false} {
		profile.DHCP = dhcp
		if err := store.Upsert(profile); err != nil {
			t.Fatal(err)
		}
		profiles, err := store.Load()
		if err != nil {
			t.Fatal(err)
		}
		if len(profiles) != 1 || profiles[0].DHCP != dhcp || profiles[0].IPv4 != profile.IPv4 {
			t.Fatalf("unexpected profiles after DHCP=%v: %#v", dhcp, profiles)
		}
	}
	other := Profile{Name: "other", IPv4: profile.IPv4, DHCP: true}
	if err := store.Upsert(other); err != nil {
		t.Fatal(err)
	}
	other.DHCP = false
	if err := store.Upsert(other); err == nil || !strings.Contains(err.Error(), "IPv4") {
		t.Fatalf("expected conflict when switching back to static, got %v", err)
	}
	profiles, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 2 || profiles[1].Name != other.Name || !profiles[1].DHCP || profiles[1].IPv4 != other.IPv4 {
		t.Fatalf("failed toggle changed saved profile: %#v", profiles)
	}
}

func TestStoreUpsertDHCPOtherConflicts(t *testing.T) {
	for _, tc := range []struct {
		name     string
		existing Profile
		incoming Profile
		want     string
	}{
		{
			name:     "device",
			existing: Profile{DevName: "tun-office"}, incoming: Profile{DevName: "tun-office"},
			want: "virtual device",
		},
		{
			name:     "listener",
			existing: Profile{Listeners: []string{"tcp://0.0.0.0:11010"}},
			incoming: Profile{Listeners: []string{" TCP://0.0.0.0:11010 "}},
			want:     "listener",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewStore(t.TempDir())
			tc.existing.Name, tc.incoming.Name = "existing", "incoming"
			tc.existing.DHCP, tc.incoming.DHCP = true, true
			if err := store.Upsert(tc.existing); err != nil {
				t.Fatal(err)
			}
			if err := store.Upsert(tc.incoming); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %s conflict, got %v", tc.want, err)
			}
		})
	}
}
