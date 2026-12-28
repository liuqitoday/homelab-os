package observe

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSiteConfigJSONShape(t *testing.T) {
	data := []byte(`{"gateway":{"address":"10.0.0.1","identityFile":"/keys/gateway","knownHostsFile":"/keys/known_hosts"},"accessPoint":{"address":"10.0.0.2","identityFile":"/keys/ap","knownHostsFile":"/keys/known_hosts","legacySSH":true},"interfaces":{"wan":"pppoe0","physical":"eth0","lan":"br-lan","iptv":"eth0.30"},"openClash":{"url":"http://127.0.0.1:9090","secretFile":"/keys/clash","group":"GLOBAL"},"playlistURL":"http://10.0.0.1/list.m3u","dockerSocket":"/var/run/docker.sock","pingTarget":"1.1.1.1"}`)
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Gateway.Address != "10.0.0.1" || cfg.AccessPoint.Address != "10.0.0.2" || !cfg.AccessPoint.LegacySSH || cfg.Interfaces.WAN != "pppoe0" || cfg.Interfaces.IPTV != "eth0.30" || cfg.OpenClash.URL != "http://127.0.0.1:9090" || cfg.DockerSocket != "/var/run/docker.sock" {
		t.Fatalf("site config fields did not decode: %+v", cfg)
	}
}

func TestTargetRejectsUnsafeKeysAndNonPrivateHosts(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "identity")
	known := filepath.Join(dir, "known_hosts")
	if err := os.WriteFile(key, []byte("synthetic private key"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(known, []byte("synthetic known host"), 0644); err != nil {
		t.Fatal(err)
	}
	good := Target{Address: "10.0.0.1", IdentityFile: key, KnownHostsFile: known}
	if err := good.Validate(); err != nil {
		t.Fatalf("valid synthetic target rejected: %v", err)
	}
	for _, addr := range []string{"gateway.example", "8.8.8.8", "root@10.0.0.1", "10.0.0.1;touch"} {
		target := good
		target.Address = addr
		if target.Validate() == nil {
			t.Errorf("accepted unsafe address %q", addr)
		}
	}
	if err := (Target{Address: "10.0.0.1", IdentityFile: key + " bad", KnownHostsFile: known}).Validate(); err == nil {
		t.Fatal("accepted key path with whitespace")
	}
}

func TestPrivateURLRequiresLiteralPrivateAddress(t *testing.T) {
	for _, value := range []string{"http://127.0.0.1:9090", "https://10.0.0.2/api"} {
		if !privateURL(value) {
			t.Errorf("rejected private endpoint %q", value)
		}
	}
	for _, value := range []string{"http://example.com", "http://8.8.8.8", "http://user@10.0.0.1", "file:///tmp/x"} {
		if privateURL(value) {
			t.Errorf("accepted unsafe endpoint %q", value)
		}
	}
}
