// Package geoip places an IP address at a city, for the sharing activity
// map: where a share link was opened from. It reads DB-IP's free "IP to City
// Lite" database (CC BY 4.0, https://db-ip.com), a MaxMind DB file baked into
// the API image, so no visitor's address leaves the drive to be looked up.
package geoip

import (
	"net/netip"
	"strings"

	"github.com/oschwald/maxminddb-golang/v2"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// DB is an open database. A nil *DB places nothing.
type DB struct{ r *maxminddb.Reader }

// Open opens the database at path; "" means geolocation is off.
func Open(path string) (*DB, error) {
	if path == "" {
		return nil, nil
	}
	r, err := maxminddb.Open(path)
	if err != nil {
		return nil, err
	}
	return &DB{r: r}, nil
}

type names struct {
	En string `maxminddb:"en"`
}

type record struct {
	City struct {
		Names names `maxminddb:"names"`
	} `maxminddb:"city"`
	Country struct {
		ISOCode string `maxminddb:"iso_code"`
		Names   names  `maxminddb:"names"`
	} `maxminddb:"country"`
	Subdivisions []struct {
		Names names `maxminddb:"names"`
	} `maxminddb:"subdivisions"`
	Location struct {
		Latitude  float64 `maxminddb:"latitude"`
		Longitude float64 `maxminddb:"longitude"`
	} `maxminddb:"location"`
}

// Locate returns where ip is, or nil for private, loopback and unknown
// addresses.
func (d *DB) Locate(ip string) *core.GeoPlace {
	if d == nil || d.r == nil {
		return nil
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return nil
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsUnspecified() {
		return nil
	}
	var rec record
	res := d.r.Lookup(addr)
	if !res.Found() || res.Decode(&rec) != nil || rec.Country.ISOCode == "" {
		return nil
	}
	p := &core.GeoPlace{Country: rec.Country.ISOCode, CountryName: rec.Country.Names.En, City: rec.City.Names.En,
		Lat: rec.Location.Latitude, Lon: rec.Location.Longitude}
	if len(rec.Subdivisions) > 0 {
		p.Region = rec.Subdivisions[0].Names.En
	}
	return p
}

// Close releases the database.
func (d *DB) Close() error {
	if d == nil || d.r == nil {
		return nil
	}
	return d.r.Close()
}
