package observe

import (
	"slices"
	"strings"
	"testing"
	"time"
)

const syntheticXiaomiInfo = `
apcli0    ESSID: unknown
          Access Point: 00:00:00:00:00:00
          Mode: Master  Channel: 8 (2.447 GHz)
          Tx-Power: unknown  Link Quality: 10/100
          Signal: 176917387  Noise: -55
          Bit Rate: unknown
          Type: wext  HW Mode(s): 802.11nax

wl0       ESSID: LabNet 5G
          Access Point: 02:00:00:00:10:01
          Mode: Master  Channel: 40 (5.200 GHz)
          Tx-Power: 23 dBm  Link Quality: 10/100
          Signal: 0  Noise: -55
          Bit Rate: 4803.0
          Type: wext  HW Mode(s): 802.11anacax

wl1       ESSID: "LabNet 2.4"
          Access Point: 02:00:00:00:10:02
          Mode: Master  Channel: 8 (2.447 GHz)
          Tx-Power: 24 dBm  Link Quality: 10/100
          Signal: -59  Noise: -55
          Bit Rate: 1147.0
          Type: wext  HW Mode(s): 802.11bgnax

wl5       ESSID: MeshLab
          Access Point: 02:00:00:00:10:05
          Mode: Master  Channel: 40 (5.200 GHz)
          Tx-Power: 23 dBm  Link Quality: 10/100
          Signal: 0  Noise: -55
          Bit Rate: 4803.0
          Type: wext  HW Mode(s): 802.11anacax
`

const syntheticXiaomiStations = `__IF__ wl0
ifname: wl0
ssid: LabNet 5G
channel: 40
CLIENT_MAC |PHY|SECU|RSSI|NOISE|SNR|RX_RATE|RX_UC(pkt)|RX_UC(kbyte)|RX_MC(pkt)|RX_MC(kbyte)|TX_RATE|TX_UC(pkt)|TX_UC(kbyte)|TX_MC(pkt)|TX_MC(kbyte)|IDLE(ms)|MBAND|CONN_T(s)|MAXRATE
02:00:00:00:20:01 ac WPA2PSK -61 -95 34 1.0 0 0 0 0 150.0 0 0 0 0 0 0 93866 150
02:00:00:00:20:02 ax WPA2PSK -33 -95 62 1.0 0 0 0 0 1201.0 0 0 0 0 0 0 142366 1201
__IF__ wl1
ifname: wl1
CLIENT_MAC |PHY|SECU|RSSI|NOISE|SNR|RX_RATE|RX_UC(pkt)|RX_UC(kbyte)|RX_MC(pkt)|RX_MC(kbyte)|TX_RATE|TX_UC(pkt)|TX_UC(kbyte)|TX_MC(pkt)|TX_MC(kbyte)|IDLE(ms)|MBAND|CONN_T(s)|MAXRATE
02:00:00:00:20:03 n WPA2PSK -44 -95 51 1.0 0 0 0 0 60.0 0 0 0 0 0 0 188885 150
__IF__ wl5
No station connected
`

func TestParseXiaomiWirelessMetadataAndStations(t *testing.T) {
	radios := parseRadios(syntheticXiaomiInfo)
	if len(radios) != 3 {
		t.Fatalf("parseRadios() returned %d radios, want 3: %+v", len(radios), radios)
	}
	if radios[0].Interface != "wl0" || radios[0].SSID != "LabNet 5G" || radios[0].BSSID != "02:00:00:00:10:01" {
		t.Fatalf("unexpected first radio: %+v", radios[0])
	}
	if radios[0].Band != "5 GHz" || radios[0].Channel != 40 || radios[0].FrequencyMHz != 5200 {
		t.Fatalf("unexpected first radio channel: %+v", radios[0])
	}
	if radios[0].TxPowerDbm == nil || *radios[0].TxPowerDbm != 23 {
		t.Fatalf("first radio TX power = %v, want 23", radios[0].TxPowerDbm)
	}
	if radios[0].MaxRateMbps == nil || *radios[0].MaxRateMbps != 4803 {
		t.Fatalf("first radio max rate = %v, want 4803", radios[0].MaxRateMbps)
	}
	if radios[1].SSID != "LabNet 2.4" || radios[1].Band != "2.4 GHz" || radios[1].Channel != 8 {
		t.Fatalf("unexpected second radio: %+v", radios[1])
	}

	clients, ok := parseStations(syntheticXiaomiStations, radios)
	if !ok {
		t.Fatal("parseStations() rejected the synthetic Xiaomi table")
	}
	if len(clients) != 3 {
		t.Fatalf("parseStations() returned %d clients, want 3: %+v", len(clients), clients)
	}
	first := clients["02:00:00:00:20:01"]
	if !first.Wireless || first.Interface != "wl0" || first.Band != "5 GHz" || first.Online == nil || !*first.Online {
		t.Fatalf("unexpected station identity: %+v", first)
	}
	if first.Signal == nil || *first.Signal != -61 || first.Noise == nil || *first.Noise != -95 || first.SNR == nil || *first.SNR != 34 {
		t.Fatalf("unexpected station RF fields: %+v", first)
	}
	if first.Rx == nil || *first.Rx != 1 || first.Tx == nil || *first.Tx != 150 {
		t.Fatalf("unexpected station link rates: %+v", first)
	}
	if first.ConnectedSec == nil || *first.ConnectedSec != 93866 {
		t.Fatalf("connected duration = %v, want 93866", first.ConnectedSec)
	}
}

func TestParseStandardStationFormatsKeepMissingFieldsUnknown(t *testing.T) {
	radios := []Radio{{Interface: "wl0", Band: "5 GHz"}}
	input := strings.Join([]string{
		"__IF__ wl0",
		"02:00:00:00:30:01 192.0.2.2 0x1 -52 dBm -95 dBm 43 1201M 80 0 0 0 866M",
		"02:00:00:00:30:02 -67 dBm / -92 dBm (SNR 25) 433.3 MBit/s",
		"02:00:00:00:30:03 unknown unknown",
	}, "\n")
	clients, ok := parseStations(input, radios)
	if !ok || len(clients) != 3 {
		t.Fatalf("parseStations() = (%d clients, %v), want 3, true", len(clients), ok)
	}
	legacy := clients["02:00:00:00:30:01"]
	if *legacy.Signal != -52 || *legacy.Noise != -95 || *legacy.SNR != 43 || *legacy.Rx != 1201 || *legacy.Tx != 866 {
		t.Fatalf("legacy table parsed incorrectly: %+v", legacy)
	}
	slash := clients["02:00:00:00:30:02"]
	if *slash.Signal != -67 || *slash.Noise != -92 || *slash.SNR != 25 || *slash.Rx != 433.3 || *slash.Tx != 433.3 {
		t.Fatalf("slash format parsed incorrectly: %+v", slash)
	}
	unknown := clients["02:00:00:00:30:03"]
	if !unknown.Wireless || unknown.Signal != nil || unknown.Noise != nil || unknown.SNR != nil || unknown.Rx != nil || unknown.Tx != nil {
		t.Fatalf("missing measurements were fabricated: %+v", unknown)
	}
}

func TestAccessPointProbeReportsDeviceAndRadioInfo(t *testing.T) {
	data := strings.Join([]string{
		"__BOARD__",
		`{"kernel":"1.2.3-synthetic","hostname":"ap-lab","system":"Synthetic CPU","model":"Example AP Reference","board_name":"lab,ap","release":{"distribution":"OpenWrt","version":"1.0-test","revision":"lab-rev"}}`,
		"__IWINFO__",
		syntheticXiaomiInfo,
		"__STATIONS__",
		syntheticXiaomiStations,
		"__UPTIME__",
		"206313.11 819130.82",
	}, "\n")
	health := &Health{Load: func() *float64 { v := 1.0; return &v }()}
	at := time.Unix(1234, 0)
	ap, clients, ok := parseAccessPointProbe(data, health, "192.0.2.10", at)
	if !ok || ap == nil {
		t.Fatalf("parseAccessPointProbe() = (%+v, %d clients, %v)", ap, len(clients), ok)
	}
	if ap.Model != "Example AP Reference" || ap.Kernel != "1.2.3-synthetic" || ap.Version != "1.0-test" || ap.Hostname != "ap-lab" {
		t.Fatalf("unexpected AP metadata: %+v", ap)
	}
	if ap.UptimeSec == nil || *ap.UptimeSec != 206313 || ap.Health != health || ap.At != 1234 {
		t.Fatalf("unexpected AP sampling metadata: %+v", ap)
	}
	if len(ap.Radios) != 3 {
		t.Fatalf("AP radios = %d, want 3", len(ap.Radios))
	}
	if ap.Radios[0].Clients == nil || *ap.Radios[0].Clients != 2 || ap.Radios[2].Clients == nil || *ap.Radios[2].Clients != 0 {
		t.Fatalf("unexpected radio client counts: %+v", ap.Radios)
	}
}

func TestAccessPointProbeDoesNotClaimSuccessWhenStationsAreMissing(t *testing.T) {
	data := "__BOARD__\n{}\n__IWINFO__\n" + syntheticXiaomiInfo + "\n__STATIONS__\n__UPTIME__\n10.0 20.0\n"
	ap, clients, ok := parseAccessPointProbe(data, nil, "192.0.2.10", time.Unix(1, 0))
	if ok || len(clients) != 0 || ap == nil {
		t.Fatalf("missing station section returned ap=%v clients=%v ok=%v", ap, clients, ok)
	}
	if ap.Model != "" || ap.Hostname != "" || ap.Kernel != "" {
		t.Fatalf("empty board data fabricated metadata: %+v", ap)
	}
}

func TestUnqueriedRadioDoesNotFabricateZeroClients(t *testing.T) {
	extra := `
wl18      ESSID: LabVAP
          Access Point: 02:00:00:00:10:18
          Mode: Master  Channel: 149 (5.745 GHz)
          Tx-Power: 20 dBm  Link Quality: 10/100
          Signal: 0  Noise: -92
          Bit Rate: 1201.0
          Type: wext  HW Mode(s): 802.11anacax
`
	data := strings.Join([]string{
		"__BOARD__",
		`{"kernel":"1.2.3-synthetic","hostname":"ap-lab","model":"Example AP Reference"}`,
		"__IWINFO__",
		syntheticXiaomiInfo + extra,
		"__STATIONS__",
		syntheticXiaomiStations,
		"__UPTIME__",
		"206313.11 819130.82",
	}, "\n")
	ap, _, ok := parseAccessPointProbe(data, nil, "192.0.2.10", time.Unix(1, 0))
	if ok || ap == nil || len(ap.Radios) != 4 {
		t.Fatalf("unexpected probe result: ap=%+v ok=%v", ap, ok)
	}
	if ap.Radios[3].Interface != "wl18" || ap.Radios[3].Clients != nil {
		t.Fatalf("unqueried radio fabricated a client count: %+v", ap.Radios[3])
	}
}

func TestLegacySSHIsExplicitAndWirelessProbeIsFixed(t *testing.T) {
	regular := Target{Address: "192.0.2.10", IdentityFile: "/keys/gateway", KnownHostsFile: "/keys/known_hosts"}
	args, err := regular.sshArgs(wireless)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(args, "-oHostKeyAlgorithms=+ssh-rsa") {
		t.Fatal("legacy host key support was enabled without legacySSH")
	}
	legacy := regular
	legacy.LegacySSH = true
	args, err = legacy.sshArgs(wireless)
	if err != nil {
		t.Fatal(err)
	}
	for _, option := range []string{
		"-oHostKeyAlgorithms=+ssh-rsa",
		"-oKexAlgorithms=+diffie-hellman-group14-sha1",
		"-oPasswordAuthentication=no",
	} {
		if !slices.Contains(args, option) {
			t.Errorf("legacy ssh args missing %q: %v", option, args)
		}
	}
	destination := -1
	for i, arg := range args {
		if arg == "root@192.0.2.10" {
			destination = i
			break
		}
	}
	if destination < 0 {
		t.Fatalf("ssh args missing destination: %v", args)
	}
	for _, option := range []string{
		"-oHostKeyAlgorithms=+ssh-rsa",
		"-oPubkeyAcceptedAlgorithms=+ssh-rsa",
		"-oKexAlgorithms=+diffie-hellman-group14-sha1",
		"-oCiphers=+aes128-ctr",
	} {
		if slices.Index(args[:destination], option) < 0 {
			t.Errorf("legacy ssh option %q must precede destination: %v", option, args)
		}
	}
	command := commands[wireless]
	for _, marker := range []string{"__BOARD__", "__IWINFO__", "__STATIONS__", "__UPTIME__", "__HEALTH__"} {
		if !strings.Contains(command, marker) {
			t.Errorf("wireless allowlist command missing %q", marker)
		}
	}
	if strings.Contains(strings.ToLower(command), "password") || strings.Contains(command, "trafficd hw") {
		t.Fatalf("wireless probe unexpectedly includes credentials or the oversized trafficd dump: %q", command)
	}
}

func TestSSHControlPathIsIsolatedPerProbe(t *testing.T) {
	regular := Target{Address: "192.0.2.10", IdentityFile: "/keys/gateway", KnownHostsFile: "/keys/known_hosts"}
	paths := map[string]probe{}
	for _, p := range []probe{archive, interfaces, clients, firewall, wireless} {
		args, err := regular.sshArgs(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, option := range []string{"-oControlMaster=auto", "-oControlPersist=15s"} {
			if !slices.Contains(args, option) {
				t.Fatalf("ssh args missing %q for probe %d", option, p)
			}
		}
		path := ""
		for _, arg := range args {
			if strings.HasPrefix(arg, "-oControlPath=") {
				path = strings.TrimPrefix(arg, "-oControlPath=")
				break
			}
		}
		if path == "" {
			t.Fatalf("ssh args missing control path for probe %d", p)
		}
		if !strings.HasPrefix(path, "/run/homelab/%C-") {
			t.Errorf("control path for probe %d does not use the private runtime hash: %q", p, path)
		}
		if strings.Contains(path, regular.Address) || strings.Contains(path, regular.IdentityFile) {
			t.Errorf("control path for probe %d exposes target details: %q", p, path)
		}
		if previous, exists := paths[path]; exists {
			t.Errorf("probes %d and %d share control path %q", previous, p, path)
		}
		paths[path] = p
	}
}
