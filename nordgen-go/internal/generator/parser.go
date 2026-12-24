package generator

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"nordgen/internal/constants"
	"nordgen/internal/models"
	"nordgen/internal/textutil"
	"nordgen/internal/wireguard"
)

const earthRadiusKM = 6371.0

func parseServers(rawServers []models.RawServer, observer *models.Coordinates, reqGroups []string, excludeDedicated, useIP bool) []models.Server {
	var combinations [constants.GroupSetCount]string
	var required, excluded constants.GroupSet
	for _, id := range reqGroups {
		mask := constants.GroupMask(id)
		if mask == 0 {
			return nil
		}
		required |= mask
	}
	if excludeDedicated {
		excluded = constants.GroupMask(constants.GroupDedicatedID)
	}

	var observerLatitudeRadians float64
	var observerLongitudeRadians float64
	var observerLatitudeCosine float64
	if observer != nil {
		observerLatitudeRadians = observer.Latitude * math.Pi / 180
		observerLongitudeRadians = observer.Longitude * math.Pi / 180
		observerLatitudeCosine = math.Cos(observerLatitudeRadians)
	}

	parsed := make([]models.Server, 0, len(rawServers))
	for _, raw := range rawServers {
		if raw.Load < 0 || raw.Load > 100 || len(raw.Locations) == 0 {
			continue
		}

		var groups constants.GroupSet
		for _, group := range raw.Groups {
			groups |= constants.GroupMask(group.Identifier)
		}
		if groups == 0 || groups&excluded != 0 || groups&required != required {
			continue
		}

		hostname := lowerName(raw.Hostname)
		if err := wireguard.ValidateEndpoint(hostname); err != nil {
			continue
		}

		station := textutil.TrimSpace(raw.Station)
		if useIP {
			address, err := wireguard.ParseAddress(station)
			if err != nil {
				continue
			}
			station = address.String()
		}

		publicKey := findPublicKey(raw.Technologies)
		if err := wireguard.ValidateKey(publicKey); err != nil {
			continue
		}

		location := raw.Locations[0]
		if !validCoordinates(location.Latitude, location.Longitude) {
			continue
		}
		country := textutil.TrimSpace(location.Country.Name)
		city := textutil.TrimSpace(location.Country.City.Name)
		if country == "" || city == "" {
			continue
		}

		name, _, _ := strings.Cut(hostname, ".")
		if combinations[groups] == "" {
			combinations[groups] = groups.Combination()
		}

		distance := 0.0
		if observer != nil {
			distance = calculateDistance(
				observerLatitudeRadians,
				observerLongitudeRadians,
				observerLatitudeCosine,
				location.Latitude,
				location.Longitude,
			)
		}

		parsed = append(parsed, models.Server{
			Name:      name,
			Hostname:  hostname,
			Station:   station,
			Load:      raw.Load,
			Country:   country,
			City:      city,
			PublicKey: publicKey,
			Distance:  distance,
			Combo:     combinations[groups],
		})
	}

	return parsed
}

func lowerName(value string) string {
	value = strings.ReplaceAll(textutil.TrimSpace(value), "\u0130", "i\u0307")
	if !strings.Contains(value, "\u03a3") {
		return strings.ToLower(value)
	}
	var result strings.Builder
	result.Grow(len(value))
	for index, r := range value {
		if r == '\u03a3' && isFinalSigma(value[:index], value[index+len("\u03a3"):]) {
			result.WriteRune('\u03c2')
		} else {
			result.WriteRune(unicode.ToLower(r))
		}
	}
	return result.String()
}

func isFinalSigma(before, after string) bool {
	previous := strings.LastIndexFunc(before, caseSignificant)
	if previous < 0 || !startsCased(before[previous:]) {
		return false
	}
	next := strings.IndexFunc(after, caseSignificant)
	return next < 0 || !startsCased(after[next:])
}

func startsCased(value string) bool {
	r, _ := utf8.DecodeRuneInString(value)
	return unicode.In(r, unicode.LC, unicode.Other_Lowercase, unicode.Other_Uppercase)
}

func caseSignificant(r rune) bool {
	const wordPunctuation = "'.:\u00b7\u0387\u055f\u05f4\u2018\u2019\u2024\u2027\ufe13\ufe52\ufe55\uff07\uff0e\uff1a"
	return !strings.ContainsRune(wordPunctuation, r) && !unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf, unicode.Lm, unicode.Sk)
}

func findPublicKey(technologies []models.RawTechnology) string {
	for _, technology := range technologies {
		for _, metadata := range technology.Metadata {
			if metadata.Name == "public_key" {
				if value := textutil.TrimSpace(metadata.Value); value != "" {
					return value
				}
			}
		}
	}
	return ""
}

func validCoordinates(latitude, longitude float64) bool {
	return latitude >= -90 && latitude <= 90 && longitude >= -180 && longitude <= 180
}

func calculateDistance(observerLatitudeRadians, observerLongitudeRadians, observerLatitudeCosine, latitude, longitude float64) float64 {
	latitudeRadians := latitude * math.Pi / 180
	latitudeDelta := latitudeRadians - observerLatitudeRadians
	longitudeDelta := longitude*math.Pi/180 - observerLongitudeRadians

	latitudeSine := math.Sin(latitudeDelta / 2)
	longitudeSine := math.Sin(longitudeDelta / 2)
	a := latitudeSine*latitudeSine + observerLatitudeCosine*math.Cos(latitudeRadians)*longitudeSine*longitudeSine
	a = math.Max(0, math.Min(1, a))
	return earthRadiusKM * 2 * math.Asin(math.Sqrt(a))
}
