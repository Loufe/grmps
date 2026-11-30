package endpoint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

type AnniversaryOptions struct {
	On, Day, Dates, AsOf, Timezone, Locale string
	Month, Limit                           int
	Types                                  []string
}

func (options AnniversaryOptions) Validate() error { return checkEventTypes(options.Types) }

func checkEventTypes(types []string) error {
	for _, kind := range types {
		if strings.TrimSpace(kind) == "" {
			return errors.New("event type must be nonempty")
		}
	}
	return nil
}

// Anniversary is one matching event and, when its date is a single point in a
// known year, that Gregorian year and the years since it.
type Anniversary struct {
	Record          resource.Object `json:"record"`
	GregorianYear   *int            `json:"gregorian_year,omitempty"`
	YearsSince      *int            `json:"years_since,omitempty"`
	YearsSinceKnown bool            `json:"years_since_known"`
}

// AnniversaryList is the anniversaries falling on the selected dates, counted
// from as_of in timezone. It holds both the entries and the native event
// records; the command prints one of them.
type AnniversaryList struct {
	Anniversaries []Anniversary     `json:"anniversaries,omitzero"`
	Count         int               `json:"count"`
	Total         *int              `json:"total"`
	Complete      bool              `json:"complete"`
	Dates         string            `json:"dates"`
	AsOf          string            `json:"as_of"`
	Timezone      string            `json:"timezone"`
	Records       []resource.Object `json:"records,omitzero"`
}

func AnniversaryQuery(ctx context.Context, client *gramps.Client, options AnniversaryOptions, selection dates.AnniversarySelection) (AnniversaryList, error) {
	if err := options.Validate(); err != nil {
		return AnniversaryList{}, err
	}
	if err := dates.AnniversaryDates(selection.Dates); err != nil {
		return AnniversaryList{}, err
	}
	query := url.Values{"dates": {selection.Dates}, "profile": {"all"}, "sort": {"-date"}}
	if options.Locale != "" {
		query.Set("locale", options.Locale)
	}
	if len(options.Types) > 0 {
		rules := []any{}
		for _, kind := range options.Types {
			rules = append(rules, map[string]any{"name": "HasType", "values": []any{kind}})
		}
		body, _ := resource.EncodeText(resource.Object{"function": "or", "rules": rules})
		query.Set("rules", body)
	}
	collection, err := resource.ReadPages(ctx, client, "events/", query, resource.Paging{Page: 1, Size: 100, Limit: options.Limit, All: true})
	if err != nil {
		return AnniversaryList{}, err
	}
	items := []Anniversary{}
	for _, event := range collection.Records {
		// Year counts are only meaningful for a single point with known year.
		// The native serial day converts all supported calendars to Gregorian.
		date := event.Obj("date")
		item := Anniversary{Record: event}
		values, _, err := date.ArrayField("dateval")
		if err != nil {
			return AnniversaryList{}, err
		}
		knownYear := false
		if len(values) >= 3 {
			year, err := resource.JSONInt(values[2])
			knownYear = err == nil && year != 0
		}
		if knownYear && date.Str("modifier") == "0" {
			serial, err := strconv.ParseInt(date.Str("sortval"), 10, 64)
			if year, ok := dates.GregorianYear(serial); err == nil && ok {
				since := selection.AsOf.Year() - year
				item.GregorianYear, item.YearsSince, item.YearsSinceKnown = &year, &since, true
			}
		}
		items = append(items, item)
	}
	return AnniversaryList{Anniversaries: items, Count: len(items), Total: collection.Total, Complete: collection.Complete, Dates: selection.Dates, AsOf: selection.AsOf.Format("2006-01-02"), Timezone: selection.Timezone, Records: collection.Records}, nil
}

// CredentialRequestError retains status/classification and non-credential
// field validation messages while dropping any server message that could echo
// a query/body credential.
func CredentialRequestError(err error) error {
	var apiErr *gramps.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Redacted()
	}
	return err
}

// anniversaryCalendar reads the feed; opts.Anchor holds the anchor's Gramps ID.
func anniversaryCalendar(ctx context.Context, client *gramps.Client, token string, opts AnniversaryExportOptions) ([]byte, error) {
	if token == "" || strings.ContainsAny(token, "\r\n\x00") {
		return nil, errors.New("invalid calendar credential")
	}
	options := resource.Object{"event_types": opts.Types, "generation_depth": json.Number(strconv.Itoa(opts.Generations))}
	if opts.Anchor != "" {
		options["anchor_gramps_id"] = opts.Anchor
	}
	// The server's defaults stay the server's: each option is sent only when set.
	if opts.IncludeDeceased {
		options["living_only"] = false
	}
	if opts.AllRoles {
		options["primary_participants_only"] = false
	}
	for key, value := range map[string]string{"filter": opts.Filter, "rules": opts.Rules, "person_filter": opts.PersonFilter, "person_rules": opts.PersonRules, "locale": opts.Locale} {
		if value != "" {
			options[key] = value
		}
	}
	if opts.DateFormat != nil {
		options["date_format"] = json.Number(strconv.Itoa(*opts.DateFormat))
	}
	query, err := resource.EncodeQueryOptions(options)
	if err != nil {
		return nil, err
	}
	query.Set("token", token)
	response, err := client.Do(ctx, gramps.Request{Method: "GET", Path: "anniversaries.ics", Query: query, NoAuth: true})
	if err != nil {
		return nil, CredentialRequestError(err)
	}
	contentType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || contentType != "text/calendar" {
		return nil, errors.New("native anniversaries endpoint returned no iCalendar content")
	}
	return response.Body, nil
}

func (options AnniversaryOptions) Selection(now time.Time, defaultToday bool) (dates.AnniversarySelection, error) {
	if err := options.Validate(); err != nil {
		return dates.AnniversarySelection{}, err
	}
	return dates.SelectAnniversaries(dates.AnniversaryOptions{
		On: options.On, Day: options.Day, Dates: options.Dates,
		AsOf: options.AsOf, Timezone: options.Timezone, Month: options.Month,
	}, now, defaultToday)
}

// AnniversaryExportOptions selects the saved calendar credential and the
// feed's event types, relatives and filters. Rules and PersonRules hold encoded
// inline filter JSON; the server checks every value.
type AnniversaryExportOptions struct {
	Types                     []string
	Anchor                    string
	Generations               int
	IncludeDeceased, AllRoles bool
	Filter, Rules             string
	PersonFilter, PersonRules string
	Locale                    string
	DateFormat                *int
	Credential                []byte
}

func (opts AnniversaryExportOptions) Validate() error { return checkEventTypes(opts.Types) }

// AnniversaryFeed describes a delivered calendar feed: its size, MIME type and tree.
type AnniversaryFeed struct {
	Bytes int    `json:"bytes"`
	MIME  string `json:"mime"`
	Tree  string `json:"tree"`
}

// AnniversaryExport resolves the saved credential against the active account
// and tree, reads the native feed and rechecks the tree binding before writing
// the feed unchanged. deliver claims the destination before any request and
// runs fill with its writer; a nil writer is refused.
func AnniversaryExport(ctx context.Context, client *gramps.Client, opts AnniversaryExportOptions, deliver func(fill func(io.Writer) error) error) (*AnniversaryFeed, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	var result *AnniversaryFeed
	transfer := func(destination io.Writer) error {
		if destination == nil {
			return fault.InvalidInput(errors.New("output is required"))
		}
		token, server, tree, err := ResolveCalendarCredential(ctx, client, opts.Credential)
		if err != nil {
			return err
		}
		feed := opts
		if opts.Anchor != "" {
			person, err := resource.NewLookup(client).Find(ctx, resource.People, opts.Anchor)
			if err != nil {
				return err
			}
			if feed.Anchor = person.Str("gramps_id"); feed.Anchor == "" {
				return errors.New("native anchor has no Gramps ID")
			}
		}
		body, err := anniversaryCalendar(ctx, client, token, feed)
		var apiErr *gramps.APIError
		if errors.As(err, &apiErr) && apiErr.Fields["query.generation_depth"] != nil {
			return fmt.Errorf("--generations: %w", err)
		}
		if err != nil {
			return err
		}
		freshServer, freshTree, err := Binding(ctx, client)
		if err != nil {
			return CredentialRequestError(err)
		}
		if freshServer != server || freshTree != tree {
			return fault.Conflict(errors.New("active native tree changed during calendar export; no calendar output"))
		}
		n, err := destination.Write(body)
		if err != nil {
			return err
		}
		if n != len(body) {
			return io.ErrShortWrite
		}
		result = &AnniversaryFeed{Bytes: len(body), MIME: "text/calendar", Tree: tree}
		return nil
	}
	err := deliver(transfer)
	return result, err
}
