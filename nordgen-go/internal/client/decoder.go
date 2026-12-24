package client

import (
	"bytes"
	"encoding/json/jsontext"
	"io"

	"nordgen/internal/models"
)

type responseDecoder struct {
	decoder *jsontext.Decoder
	err     error
}

func newResponseDecoder(r io.Reader) *responseDecoder {
	return &responseDecoder{decoder: jsontext.NewDecoder(r, jsontext.AllowDuplicateNames(true))}
}

func (d *responseDecoder) skip() {
	if d.err == nil {
		d.err = d.decoder.SkipValue()
	}
}

func (d *responseDecoder) take(kind jsontext.Kind) (jsontext.Token, bool) {
	if d.err != nil {
		return jsontext.Token{}, false
	}
	if d.decoder.PeekKind() != kind {
		d.skip()
		return jsontext.Token{}, false
	}
	token, err := d.decoder.ReadToken()
	d.err = err
	return token, err == nil
}

func (d *responseDecoder) object(field func(string)) bool {
	if _, ok := d.take(jsontext.KindBeginObject); !ok {
		return false
	}
	for d.err == nil && d.decoder.PeekKind() != jsontext.KindEndObject {
		key, err := d.decoder.ReadToken()
		if err != nil {
			d.err = err
			return false
		}
		field(key.String())
	}
	_, ok := d.take(jsontext.KindEndObject)
	return ok
}

func (d *responseDecoder) array(element func()) bool {
	if _, ok := d.take(jsontext.KindBeginArray); !ok {
		return false
	}
	for d.err == nil && d.decoder.PeekKind() != jsontext.KindEndArray {
		element()
	}
	_, ok := d.take(jsontext.KindEndArray)
	return ok
}

func (d *responseDecoder) text() (string, bool) {
	t, ok := d.take(jsontext.KindString)
	if !ok {
		return "", false
	}
	return t.String(), true
}

func (d *responseDecoder) number() (float64, bool) {
	t, ok := d.take(jsontext.KindNumber)
	if !ok {
		return 0, false
	}
	v, err := t.Float()
	return v, err == nil
}

func (d *responseDecoder) load() (int, bool) {
	t, ok := d.take(jsontext.KindNumber)
	if !ok {
		return 0, false
	}
	n, err := t.Int()
	return int(n), err == nil && n >= 0 && n <= 100
}

func DecodeServerRecords(records []jsontext.Value) []models.RawServer {
	servers := make([]models.RawServer, len(records))
	for i, record := range records {
		d := newResponseDecoder(bytes.NewReader(record))
		server := d.server()
		if _, err := d.decoder.ReadToken(); err == io.EOF {
			servers[i] = server
		}
	}
	return servers
}

func (d *responseDecoder) server() models.RawServer {
	var s models.RawServer
	var hostname, load bool
	d.object(func(name string) {
		switch name {
		case "hostname":
			s.Hostname, hostname = d.text()
		case "station":
			s.Station, _ = d.text()
		case "load":
			s.Load, load = d.load()
		case "locations":
			s.Locations = nil
			first := true
			d.array(func() {
				if !first {
					d.skip()
					return
				}
				first = false
				if location, ok := d.location(); ok {
					s.Locations = []models.RawLocation{location}
				}
			})
		case "groups":
			s.Groups = d.groups()
		case "technologies":
			s.Technologies = d.technologies()
		default:
			d.skip()
		}
	})
	if !hostname || !load || len(s.Locations) == 0 || d.err != nil {
		return models.RawServer{}
	}
	return s
}

func (d *responseDecoder) location() (models.RawLocation, bool) {
	var location models.RawLocation
	var lat, lon, country bool
	d.object(func(name string) {
		switch name {
		case "latitude":
			location.Latitude, lat = d.number()
		case "longitude":
			location.Longitude, lon = d.number()
		case "country":
			location.Country, country = d.country()
		default:
			d.skip()
		}
	})
	return location, lat && lon && country
}

func (d *responseDecoder) country() (models.RawCountry, bool) {
	var country models.RawCountry
	var named, city bool
	d.object(func(name string) {
		switch name {
		case "name":
			country.Name, named = d.text()
		case "city":
			country.City.Name, city = d.stringField("name")
		default:
			d.skip()
		}
	})
	return country, named && city
}

func (d *responseDecoder) stringField(field string) (string, bool) {
	var value string
	var found bool
	d.object(func(name string) {
		if name == field {
			value, found = d.text()
		} else {
			d.skip()
		}
	})
	return value, found
}

func (d *responseDecoder) groups() []models.RawGroup {
	var groups []models.RawGroup
	d.array(func() {
		id, ok := d.stringField("identifier")
		if ok {
			groups = append(groups, models.RawGroup{Identifier: id})
		}
	})
	return groups
}

func (d *responseDecoder) technologies() []models.RawTechnology {
	var technologies []models.RawTechnology
	d.array(func() {
		var technology models.RawTechnology
		var ok bool
		d.object(func(name string) {
			if name == "metadata" {
				technology.Metadata, ok = d.metadata()
			} else {
				d.skip()
			}
		})
		if ok {
			technologies = append(technologies, technology)
		}
	})
	return technologies
}

func (d *responseDecoder) metadata() ([]models.RawMetadata, bool) {
	var metadata []models.RawMetadata
	ok := d.array(func() {
		var m models.RawMetadata
		var key, value bool
		d.object(func(name string) {
			switch name {
			case "name":
				m.Name, key = d.text()
			case "value":
				m.Value, value = d.text()
			default:
				d.skip()
			}
		})
		if key && value {
			metadata = append(metadata, m)
		}
	})
	return metadata, ok
}
