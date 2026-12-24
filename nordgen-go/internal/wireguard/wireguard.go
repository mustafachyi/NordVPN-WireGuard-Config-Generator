package wireguard

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"nordgen/internal/textutil"
)

const (
	MaxKeepalive              = 65535
	endpointPort              = 51820
	wireGuardKeyEncodedLength = 44
)

var (
	errInvalidKey      = errors.New("key must be a base64-encoded 32-byte value")
	errInvalidHostname = errors.New("endpoint hostname is invalid")
)

func ValidateKey(value string) error {
	if len(value) != wireGuardKeyEncodedLength || value[wireGuardKeyEncodedLength-1] != '=' {
		return errInvalidKey
	}
	var decoded [32]byte
	if n, err := base64.StdEncoding.Decode(decoded[:], []byte(value)); err != nil || n != len(decoded) {
		return errInvalidKey
	}
	return nil
}

func ParseAddress(value string) (netip.Addr, error) {
	return parseAddress(textutil.TrimSpace(value))
}

func parseAddress(value string) (netip.Addr, error) {
	address, err := netip.ParseAddr(value)
	if err != nil {
		return netip.Addr{}, err
	}
	zone := address.Zone()
	for i := range len(zone) {
		if !isAlphanumeric(zone[i]) && zone[i] != '-' && zone[i] != '.' && zone[i] != '_' {
			return netip.Addr{}, errors.New("invalid IPv6 scope identifier")
		}
	}
	return address, nil
}

func isAlphanumeric(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func ValidateEndpoint(value string) error {
	_, err := formatEndpoint(value)
	return err
}

func formatEndpoint(value string) (string, error) {
	value = textutil.TrimSpace(value)
	if value == "" {
		return "", errors.New("endpoint is empty")
	}
	if strings.Contains(value, ":") {
		address, err := parseAddress(value)
		if err != nil {
			return "", errors.New("endpoint IPv6 address is invalid")
		}
		return "[" + address.String() + "]", nil
	}
	if len(value) > 253 || !strings.Contains(value, ".") {
		return "", errInvalidHostname
	}
	for label := range strings.SplitSeq(value, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", errInvalidHostname
		}
		for i := range len(label) {
			if !isAlphanumeric(label[i]) && label[i] != '-' {
				return "", errInvalidHostname
			}
		}
	}
	return value, nil
}

type ConfigTemplate struct {
	prefix string
	suffix string
}

func NewConfigTemplate(privateKey, dns string, keepalive int) (*ConfigTemplate, error) {
	if err := ValidateKey(privateKey); err != nil {
		return nil, fmt.Errorf("invalid private key: %w", err)
	}
	dnsAddr, err := ParseAddress(dns)
	if err != nil {
		return nil, errors.New("invalid DNS address")
	}
	if keepalive < 0 || keepalive > MaxKeepalive {
		return nil, fmt.Errorf("keepalive must be between 0 and %d seconds", MaxKeepalive)
	}
	return &ConfigTemplate{
		prefix: "[Interface]\nPrivateKey = " + privateKey +
			"\nAddress = 10.5.0.2/16\nDNS = " + dnsAddr.String() + "\n\n[Peer]\nPublicKey = ",
		suffix: ":" + strconv.Itoa(endpointPort) + "\nPersistentKeepalive = " + strconv.Itoa(keepalive) + "\n",
	}, nil
}

func (t *ConfigTemplate) Render(publicKey, endpoint string) ([]byte, error) {
	if err := ValidateKey(publicKey); err != nil {
		return nil, fmt.Errorf("invalid public key: %w", err)
	}
	host, err := formatEndpoint(endpoint)
	if err != nil {
		return nil, fmt.Errorf("invalid endpoint: %w", err)
	}
	return []byte(t.prefix + publicKey + "\nAllowedIPs = 0.0.0.0/0, ::/0\nEndpoint = " + host + t.suffix), nil
}

func BuildConfig(privateKey, publicKey, endpoint, dns string, keepalive int) ([]byte, error) {
	template, err := NewConfigTemplate(privateKey, dns, keepalive)
	if err != nil {
		return nil, err
	}
	return template.Render(publicKey, endpoint)
}
