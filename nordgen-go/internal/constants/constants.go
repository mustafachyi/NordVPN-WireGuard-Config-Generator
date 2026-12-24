package constants

import "strings"

const (
	ServersURL = "https://api.nordvpn.com/v1/servers?limit=16384&filters[servers_technologies][identifier]=wireguard_udp&fields[station]=1&fields[hostname]=1&fields[load]=1&fields[technologies.metadata]=1&fields[locations.country.name]=1&fields[locations.country.city.name]=1&fields[locations.latitude]=1&fields[locations.longitude]=1&fields[groups.identifier]=1"
	GeoURL     = "https://api.nordvpn.com/v1/helpers/ips/insights"
	CredsURL   = "https://api.nordvpn.com/v1/users/services/credentials"

	GroupStandardID  = "legacy_standard"
	GroupP2PID       = "legacy_p2p"
	GroupDedicatedID = "legacy_dedicated_ip"
	GroupOnionID     = "legacy_onion_over_vpn"
	GroupDoubleID    = "legacy_double_vpn"
)

var groups = [...]struct {
	identifier string
	alias      string
}{
	{GroupDedicatedID, "dedicated"},
	{GroupDoubleID, "double"},
	{GroupOnionID, "onion"},
	{GroupP2PID, "p2p"},
	{GroupStandardID, "standard"},
}

type GroupSet uint8

const GroupSetCount = 1 << len(groups)

func GroupMask(identifier string) GroupSet {
	for i := range groups {
		if groups[i].identifier == identifier {
			return 1 << i
		}
	}
	return 0
}

func (set GroupSet) Combination() string {
	aliases := make([]string, 0, len(groups))
	for i := range groups {
		if set&(1<<i) != 0 {
			aliases = append(aliases, groups[i].alias)
		}
	}
	return strings.Join(aliases, "_")
}

func GroupID(alias string) (string, bool) {
	for i := range groups {
		if groups[i].alias == alias {
			return groups[i].identifier, true
		}
	}
	return "", false
}
