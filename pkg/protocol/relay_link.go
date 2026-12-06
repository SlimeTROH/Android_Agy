package protocol

import (
	"errors"
	"net/url"
	"strings"
)

type RelayLink struct {
	PublicURL     string
	TLSPin        string
	EnrollmentKey string
}

func ParseRelayLink(raw string) (RelayLink, error) {
	bad := errors.New("invalid relay link: expected an HTTP(S) origin or agy-relay://v1 link")
	raw = strings.TrimSpace(raw)
	parsed, err := url.Parse(raw)
	if err != nil || parsed.User != nil || parsed.Fragment != "" {
		return RelayLink{}, bad
	}
	link := RelayLink{PublicURL: raw}
	if parsed.Scheme == "agy-relay" {
		if parsed.Host != "v1" || parsed.Path != "" {
			return RelayLink{}, bad
		}
		query, err := url.ParseQuery(parsed.RawQuery)
		if err != nil || len(query["url"]) != 1 || len(query["tlsPin"]) > 1 || len(query["enroll"]) > 1 {
			return RelayLink{}, bad
		}
		link = RelayLink{PublicURL: query.Get("url"), TLSPin: query.Get("tlsPin"), EnrollmentKey: query.Get("enroll")}
	}
	origin, err := url.Parse(link.PublicURL)
	if err != nil || origin.Hostname() == "" || origin.User != nil || origin.RawQuery != "" ||
		origin.ForceQuery || origin.Fragment != "" || (origin.Path != "" && origin.Path != "/") ||
		(origin.Scheme != "https" && origin.Scheme != "http") {
		return RelayLink{}, bad
	}
	origin.Path = ""
	link.PublicURL = origin.String()
	return link, nil
}

func (link RelayLink) String() string {
	query := url.Values{"url": {link.PublicURL}}
	if link.TLSPin != "" {
		query.Set("tlsPin", link.TLSPin)
	}
	if link.EnrollmentKey != "" {
		query.Set("enroll", link.EnrollmentKey)
	}
	return (&url.URL{Scheme: "agy-relay", Host: "v1", RawQuery: query.Encode()}).String()
}
