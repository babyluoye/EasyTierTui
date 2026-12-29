package service

import (
	"reflect"
	"testing"

	"github.com/easytier/easytier-tui/internal/config"
)

func TestEasyTierArgsDHCP(t *testing.T) {
	for _, tc := range []struct {
		name string
		dhcp bool
		ipv4 string
		want []string
	}{
		{name: "dhcp-retains-static-ip", dhcp: true, ipv4: "10.10.0.2", want: []string{"--dhcp"}},
		{name: "dhcp-without-static-ip", dhcp: true, want: []string{"--dhcp"}},
		{name: "static-ip", ipv4: "10.10.0.2", want: []string{"--ipv4", "10.10.0.2"}},
		{name: "static-without-ip", want: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := config.Profile{DHCP: tc.dhcp, IPv4: tc.ipv4}
			if got := easyTierArgs(profile); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("easyTierArgs() = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestServiceArgsPreserveArgumentBoundaries(t *testing.T) {
	for _, dhcp := range []bool{false, true} {
		t.Run(map[bool]string{false: "static", true: "dhcp"}[dhcp], func(t *testing.T) {
			profile := config.Profile{
				Name:          "office",
				DHCP:          dhcp,
				IPv4:          "10.10.0.2",
				NetworkName:   "office network",
				NetworkSecret: "secret with spaces",
				Hostname:      "office host",
				InstanceName:  "office instance",
				DevName:       "tun-office",
				MTU:           "1380",
				Listeners:     []string{"tcp://0.0.0.0:11010", "udp://0.0.0.0:11010"},
				Peers:         []string{"tcp://main.example:11010", "udp://backup.example:11010"},
				ExtraArgs:     []string{"--custom-option", "one value with spaces"},
			}
			want := []string{"--network-name", "office network", "--network-secret", "secret with spaces"}
			if dhcp {
				want = append(want, "--dhcp")
			} else {
				want = append(want, "--ipv4", profile.IPv4)
			}
			want = append(want,
				"--hostname", "office host",
				"--instance-name", "office instance",
				"--dev-name", "tun-office",
				"--mtu", "1380",
				"--listeners", "tcp://0.0.0.0:11010", "udp://0.0.0.0:11010",
				"--peers", "tcp://main.example:11010", "udp://backup.example:11010",
				"--custom-option", "one value with spaces",
			)
			if got := easyTierArgs(profile); !reflect.DeepEqual(got, want) {
				t.Fatalf("easyTierArgs() = %#v, want %#v", got, want)
			}
			binary := "/test path/bin/easytier-core"
			wantService := append([]string{binary}, want...)
			if got := serviceArgs(binary, profile); !reflect.DeepEqual(got, wantService) {
				t.Fatalf("serviceArgs() = %#v, want %#v", got, wantService)
			}
		})
	}
}
