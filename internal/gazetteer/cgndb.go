// Package gazetteer reads place-name candidates from external gazetteers. It
// only searches and fetches explicitly identified features; choosing one for a
// Gramps place remains a reviewed decision.
package gazetteer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
)

// CGNDBURL is the Canadian Geographical Names Database web service.
const CGNDBURL = "https://geogratis.gc.ca/services/geoname/en"

const (
	maxResponseBytes = 8 << 20
	// MaxLimit is the largest page the CGNDB service returns.
	MaxLimit = 1000
)

var featureID = regexp.MustCompile(`^[A-Za-z0-9]{1,16}$`)

// provinces maps CGNDB province codes to their abbreviations and names.
var provinces = map[string][2]string{
	"10": {"NL", "Newfoundland and Labrador"}, "11": {"PE", "Prince Edward Island"}, "12": {"NS", "Nova Scotia"},
	"13": {"NB", "New Brunswick"}, "24": {"QC", "Quebec"}, "35": {"ON", "Ontario"}, "46": {"MB", "Manitoba"},
	"47": {"SK", "Saskatchewan"}, "48": {"AB", "Alberta"}, "59": {"BC", "British Columbia"}, "60": {"YT", "Yukon"},
	"61": {"NT", "Northwest Territories"}, "62": {"NU", "Nunavut"}, "72": {"UF", "Undersea Feature"}, "73": {"IW", "International Waters"},
}

// CGNDB is a bounded read-only client for the Canadian Geographical Names Database.
type CGNDB struct {
	BaseURL, Version string
	HTTP             *http.Client
}

type Jurisdiction struct {
	Province     string `json:"province"`
	ProvinceName string `json:"province_name"`
	Location     string `json:"location,omitempty"`
}

// Feature is one CGNDB name record. Status is official, alternate or
// previouslyOfficial; Historical marks names no longer official.
type Feature struct {
	Source       string       `json:"source"`
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	FeatureType  string       `json:"feature_type"`
	Status       string       `json:"status"`
	Historical   bool         `json:"historical"`
	Jurisdiction Jurisdiction `json:"jurisdiction"`
	Latitude     json.Number  `json:"latitude"`
	Longitude    json.Number  `json:"longitude"`
	DecisionDate string       `json:"decision_date,omitempty"`
	URL          string       `json:"url"`
	DataURL      string       `json:"data_url"`
}

// Label identifies the feature, its type, jurisdiction and status for a
// reference link description.
func (f Feature) Label() string {
	place := f.Jurisdiction.Province
	if f.Jurisdiction.Location != "" {
		place = f.Jurisdiction.Location + ", " + place
	}
	return fmt.Sprintf("CGNDB %s: %s (%s, %s; %s)", f.ID, f.Name, f.FeatureType, place, f.Status)
}

type SearchOptions struct {
	Query, Province, Type string
	Limit                 int
}

// SearchResult lists name matches only; Complete is false when the limit may
// have hidden further candidates.
type SearchResult struct {
	Query      string    `json:"query"`
	URL        string    `json:"url"`
	Candidates []Feature `json:"candidates"`
	Complete   bool      `json:"complete"`
}

type rawCode struct {
	Code string `json:"code"`
}

type rawName struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Status    rawCode     `json:"status"`
	Concise   rawCode     `json:"concise"`
	Province  rawCode     `json:"province"`
	Location  string      `json:"location"`
	Latitude  json.Number `json:"latitude"`
	Longitude json.Number `json:"longitude"`
	Decision  string      `json:"decision"`
}

// ProvinceCode accepts a CGNDB province code or abbreviation such as ON.
func ProvinceCode(value string) (string, error) {
	for code, names := range provinces {
		if value == code || strings.EqualFold(value, names[0]) {
			return code, nil
		}
	}
	return "", fault.InvalidInput(fmt.Errorf("unknown CGNDB province %q; use an abbreviation such as ON or a numeric code such as 35", value))
}

func (c CGNDB) Search(ctx context.Context, opts SearchOptions) (SearchResult, error) {
	if strings.TrimSpace(opts.Query) == "" {
		return SearchResult{}, fault.InvalidInput(errors.New("search needs a place name"))
	}
	values := url.Values{"q": {opts.Query}, "num": {strconv.Itoa(opts.Limit)}}
	if opts.Province != "" {
		code, err := ProvinceCode(opts.Province)
		if err != nil {
			return SearchResult{}, err
		}
		values.Set("province", code)
	}
	if opts.Type != "" {
		values.Set("concise", strings.ToUpper(opts.Type))
	}
	query := values.Encode()
	var body struct {
		Items []rawName `json:"items"`
	}
	if err := c.get(ctx, "/geonames.json?"+query, &body); err != nil {
		return SearchResult{}, err
	}
	result := SearchResult{Query: opts.Query, URL: c.BaseURL + "/geonames.html?" + query, Candidates: []Feature{}, Complete: len(body.Items) < opts.Limit}
	for _, item := range body.Items {
		result.Candidates = append(result.Candidates, c.feature(item))
	}
	return result, nil
}

// Feature fetches one explicitly selected CGNDB name record by its ID.
func (c CGNDB) Feature(ctx context.Context, id string) (Feature, error) {
	if !featureID.MatchString(id) {
		return Feature{}, fault.InvalidInput(fmt.Errorf("invalid CGNDB feature ID %q", id))
	}
	var item rawName
	if err := c.get(ctx, "/geonames/"+id+".json", &item); err != nil {
		return Feature{}, err
	}
	if item.ID != id {
		return Feature{}, fmt.Errorf("CGNDB returned feature %q for %q", item.ID, id)
	}
	return c.feature(item), nil
}

func (c CGNDB) feature(item rawName) Feature {
	province := provinces[item.Province.Code]
	if province[0] == "" {
		province[0] = item.Province.Code
	}
	record := c.BaseURL + "/geonames/" + url.PathEscape(item.ID)
	return Feature{
		Source: "cgndb", ID: item.ID, Name: item.Name, FeatureType: item.Concise.Code,
		Status: item.Status.Code, Historical: item.Status.Code == "previouslyOfficial",
		Jurisdiction: Jurisdiction{Province: province[0], ProvinceName: province[1], Location: item.Location},
		Latitude:     item.Latitude, Longitude: item.Longitude, DecisionDate: item.Decision,
		URL: record + ".html", DataURL: record + ".json",
	}
}

func (c CGNDB) get(ctx context.Context, path string, target any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	version := c.Version
	if version == "" {
		version = "dev"
	}
	req.Header.Set("User-Agent", "grmps/"+version)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("CGNDB request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("CGNDB returned %s for %s", resp.Status, req.URL)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("CGNDB response: %w", err)
	}
	if len(data) > maxResponseBytes {
		return fmt.Errorf("CGNDB response exceeds %d bytes", maxResponseBytes)
	}
	if err := json.Unmarshal(data, target); err != nil {
		return fmt.Errorf("decode CGNDB response: %w", err)
	}
	return nil
}
