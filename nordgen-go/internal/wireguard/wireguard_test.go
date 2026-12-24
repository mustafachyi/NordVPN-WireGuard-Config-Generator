package wireguard

import (
	"encoding/base64"
	"strings"
	"testing"
)

func testKey(fill byte) string {
	value := make([]byte, 32)
	for index := range value {
		value[index] = fill
	}
	return base64.StdEncoding.EncodeToString(value)
}

func TestValidateKey(t *testing.T) {
	if err := ValidateKey(testKey(1)); err != nil {
		t.Fatalf("ValidateKey(valid) error = %v", err)
	}
	for _, value := range []string{"", "not-base64", base64.StdEncoding.EncodeToString(make([]byte, 31))} {
		if err := ValidateKey(value); err == nil {
			t.Fatalf("ValidateKey(%q) succeeded", value)
		}
	}
}

func TestValidateEndpoint(t *testing.T) {
	valid := []string{"us123.nordvpn.com", "1.2.3.4", "2001:db8::1", "a-b.example.com"}
	for _, value := range valid {
		if err := ValidateEndpoint(value); err != nil {
			t.Errorf("ValidateEndpoint(%q) error = %v", value, err)
		}
	}
	invalid := []string{"", "localhost", "bad host.example", "-bad.example", "bad-.example", "bad..example", "bad.example.", "bad_example.com", "example\n.com"}
	for _, value := range invalid {
		if err := ValidateEndpoint(value); err == nil {
			t.Errorf("ValidateEndpoint(%q) succeeded", value)
		}
	}
}

func TestBuildConfig(t *testing.T) {
	privateKey := testKey(1)
	publicKey := testKey(2)
	content, err := BuildConfig(privateKey, publicKey, " 2001:db8::1 ", " 1.1.1.1 ", 25)
	if err != nil {
		t.Fatalf("BuildConfig() error = %v", err)
	}
	text := string(content)
	checks := []string{
		"PrivateKey = " + privateKey,
		"PublicKey = " + publicKey,
		"DNS = 1.1.1.1",
		"Endpoint = [2001:db8::1]:51820",
		"PersistentKeepalive = 25\n",
	}
	for _, check := range checks {
		if !strings.Contains(text, check) {
			t.Errorf("configuration missing %q", check)
		}
	}
}

func TestBuildConfigRejectsInvalidValues(t *testing.T) {
	privateKey := testKey(1)
	publicKey := testKey(2)
	tests := []struct {
		name       string
		privateKey string
		publicKey  string
		endpoint   string
		dns        string
		keepalive  int
	}{
		{name: "private key", privateKey: "bad", publicKey: publicKey, endpoint: "us1.example.com", dns: "1.1.1.1", keepalive: 25},
		{name: "public key", privateKey: privateKey, publicKey: "bad", endpoint: "us1.example.com", dns: "1.1.1.1", keepalive: 25},
		{name: "endpoint", privateKey: privateKey, publicKey: publicKey, endpoint: "bad endpoint", dns: "1.1.1.1", keepalive: 25},
		{name: "DNS", privateKey: privateKey, publicKey: publicKey, endpoint: "us1.example.com", dns: "bad", keepalive: 25},
		{name: "keepalive", privateKey: privateKey, publicKey: publicKey, endpoint: "us1.example.com", dns: "1.1.1.1", keepalive: 65536},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := BuildConfig(test.privateKey, test.publicKey, test.endpoint, test.dns, test.keepalive); err == nil {
				t.Fatal("BuildConfig() succeeded")
			}
		})
	}
}

func BenchmarkValidateKey(b *testing.B) {
	key := testKey(1)
	for b.Loop() {
		if err := ValidateKey(key); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkValidateEndpoint(b *testing.B) {
	for b.Loop() {
		if err := ValidateEndpoint("us123.nordvpn.com"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBuildConfig(b *testing.B) {
	privateKey, publicKey := testKey(1), testKey(2)
	for b.Loop() {
		if _, err := BuildConfig(privateKey, publicKey, "us123.nordvpn.com", "103.86.96.100", 25); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRender(b *testing.B) {
	template, err := NewConfigTemplate(testKey(1), "103.86.96.100", 25)
	if err != nil {
		b.Fatal(err)
	}
	publicKey := testKey(2)
	for b.Loop() {
		if _, err := template.Render(publicKey, "us123.nordvpn.com"); err != nil {
			b.Fatal(err)
		}
	}
}

func TestEndpointLimits(t *testing.T) {
	label := strings.Repeat("x", 63)
	valid := strings.Repeat(label+".", 3) + label[:61]
	if err := ValidateEndpoint(valid); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{valid + "x", label + "x.example", "a.-b.example", "a.b-.example", "\u00e9.example.com"} {
		if err := ValidateEndpoint(invalid); err == nil || err.Error() != "endpoint hostname is invalid" {
			t.Errorf("ValidateEndpoint(%q) error = %v", invalid, err)
		}
	}
}

func TestConfigTemplate(t *testing.T) {
	privateKey, publicKey := testKey(1), testKey(2)
	template, err := NewConfigTemplate(privateKey, " fe80::2%en_1 ", MaxKeepalive)
	if err != nil {
		t.Fatal(err)
	}
	for endpoint, host := range map[string]string{
		" fe80:0:0::1%eth-0.1 ":   "[fe80::1%eth-0.1]",
		"\x1cus1.example.com\x1f": "us1.example.com",
		"1.2.3.4":                 "1.2.3.4",
		"::ffff:c000:280":         "[::ffff:192.0.2.128]",
	} {
		content, err := template.Render(publicKey, endpoint)
		if err != nil {
			t.Fatal(err)
		}
		want := "[Interface]\nPrivateKey = " + privateKey + "\nAddress = 10.5.0.2/16\nDNS = fe80::2%en_1\n\n" +
			"[Peer]\nPublicKey = " + publicKey + "\nAllowedIPs = 0.0.0.0/0, ::/0\nEndpoint = " + host +
			":51820\nPersistentKeepalive = 65535\n"
		if string(content) != want {
			t.Errorf("configuration mismatch for %q: %q", endpoint, content)
		}
	}
}

func TestRejectInvalidScope(t *testing.T) {
	privateKey, publicKey := testKey(1), testKey(2)
	for _, zone := range []string{"", "zone\nextra", "zone#comment", "a%a", "a b", "\u00e9", "zone\x00"} {
		address := "fe80::1%" + zone
		if _, err := BuildConfig(privateKey, publicKey, address, "1.1.1.1", 25); err == nil || err.Error() != "invalid endpoint: endpoint IPv6 address is invalid" {
			t.Errorf("endpoint %q error = %v", address, err)
		}
		if _, err := BuildConfig(privateKey, publicKey, "us1.example.com", address, 25); err == nil || err.Error() != "invalid DNS address" {
			t.Errorf("DNS %q error = %v", address, err)
		}
	}
}

func TestBuildConfigErrorOrder(t *testing.T) {
	if _, err := BuildConfig(testKey(1), "", "", "", -1); err == nil || err.Error() != "invalid DNS address" {
		t.Fatalf("invalid DNS and peer error = %v", err)
	}
	if _, err := BuildConfig(testKey(1), "", "", "1.1.1.1", -1); err == nil || err.Error() != "keepalive must be between 0 and 65535 seconds" {
		t.Fatalf("invalid keepalive and peer error = %v", err)
	}
}
