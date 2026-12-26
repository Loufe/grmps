package identity

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// site describes one provider's person profiles. parse returns the tree that
// scopes an ID and its canonical form, empty when the ID is invalid. fromURL
// returns the ID a profile link holds, or an empty string.
type site struct {
	key, attribute, locator, format string
	parse                           func(id string) (tree, canonical string)
	fromURL                         func(*url.URL) string
}

// sharedTree scopes the IDs of a site whose people share one namespace.
const sharedTree = "shared"

// The URL shapes follow each site's Wikidata property (P2949, P535, P10554,
// P2600, P4159, P2889) and the GEDCOM EXID registry where they list the site:
// https://github.com/FamilySearch/GEDCOM-registries/tree/main/uri/exid-types
var sites = []site{
	{"ancestry", "Ancestry ID", "Ancestry tree profile", "the full person:namespace:tree key", ancestryID, ancestryURL},
	{
		"familysearch", "FamilySearch ID", "FamilySearch Family Tree profile", "a Family Tree person ID such as TEST-123",
		func(id string) (string, string) {
			return "family-tree", familySearchID.FindString(strings.ToUpper(id))
		},
		pathID(
			`familysearch\.org/(?:[a-z]{2}(?:-[a-z]+)?/)?tree/person/(?:[a-z-]+/)?([a-z0-9]{4}-[a-z0-9]{3})(?:/.*)?`,
			`familysearch\.org/ark:/61903/4:1:([a-z0-9]{4}-[a-z0-9]{3})/?`,
			`ancestors\.familysearch\.org/[a-z]{2}(?:-[a-z]+)?/([a-z0-9]{4}-[a-z0-9]{3})(?:/.*)?`,
		),
	},
	{"wikitree", "WikiTree ID", "WikiTree profile", "a profile ID such as Example-123", wikiTreeID, pathID(`wikitree\.com/wiki/([^/]+)/?`)},
	{"findagrave", "Find a Grave ID", "Find a Grave memorial", "a memorial number", numericID, pathID(`(?:[a-z]{2}(?:-[a-z]{2})?\.)?findagrave\.com/memorial/([0-9]+)(?:/.*)?`)},
	{"billiongraves", "BillionGraves ID", "BillionGraves grave", "a grave number", numericID, pathID(`(?:[a-z]+\.)?billiongraves\.com/grave/[^/]+/([0-9]+)/?`)},
	{"geneanet", "Geneanet ID", "Geneanet tree profile", "a gw.geneanet.org profile URL with p and n", geneanetID, geneanetURL},
	{"geni", "Geni ID", "Geni profile", "the number that ends a profile URL", numericID, pathID(`geni\.com/(?:people/[^/]+|profile/index)/([0-9]+)/?`)},
	{"myheritage", "MyHeritage ID", "MyHeritage tree profile", "the part of a profile URL after person- or profile-", myHeritageID, pathID(`myheritage\.(?:com|[a-z]{2}|com?\.[a-z]{2})/(?:person|profile)-([a-z0-9_-]+)(?:/.*)?`)},
	{"werelate", "WeRelate ID", "WeRelate profile", "a person page name such as Alex_Example_(1)", weRelateID, pathID(`werelate\.org/wiki/person:([^/]+)/?`)},
	{"wikidata", "Wikidata ID", "Wikidata item", "an item ID such as Q123", patternID(`^Q[1-9][0-9]*$`), pathID(`wikidata\.org/(?:wiki|entity)/(q[0-9]+)/?`)},
	{"nosorigines", "NosOrigines ID", "NosOrigines profile", "a profile number", numericID, nosOriginesURL},
	{"prdh", "PRDH ID", "PRDH individual", "an individual's number", numericID, pathID(`prdh-igd\.com/membership/[a-z]{2}/prdh/individu/([0-9]+)(?:/print)?/?`)},
}

var (
	familySearchID     = regexp.MustCompile(`^[A-Z0-9]{4}-[A-Z0-9]{3}$`)
	ancestryProfile    = regexp.MustCompile(`(?i)^ancestry\.(?:com|ca|co\.uk|com\.au|de|fr|it|mx|se|ie)/family-tree/person/tree/([0-9]+)/person/([0-9]+)(?:/.*)?$`)
	wikiTreeProfile    = regexp.MustCompile(`^[^\d\s:/?#-][^\d\s:/?#]*-[1-9][0-9]*$`)
	geneanetTree       = regexp.MustCompile(`^/[a-zA-Z0-9_-]+/?$`)
	myHeritageNumbered = regexp.MustCompile(`^[1-9][0-9]*_([0-9]+_[0-9]+)$`)
	myHeritageToken    = regexp.MustCompile(`^([A-Z0-9]+)-[1-9][0-9]*$`)
	weRelatePerson     = regexp.MustCompile(`^[^\s:/?#]+_\([1-9][0-9]*\)$`)
)

func siteFor(provider string) *site {
	for i := range sites {
		if sites[i].key == provider {
			return &sites[i]
		}
	}
	return nil
}

func providerKeys() []string {
	keys := make([]string, 0, len(sites))
	for _, site := range sites {
		keys = append(keys, site.key)
	}
	return keys
}

// SiteSummaries describes each supported site as its key, attribute type and ID format.
func SiteSummaries() []string {
	summaries := make([]string, 0, len(sites))
	for _, site := range sites {
		summaries = append(summaries, site.key+": "+site.attribute+", "+site.format)
	}
	return summaries
}

func hostPath(link *url.URL) string {
	return strings.TrimPrefix(strings.ToLower(link.Host), "www.") + link.Path
}

// pathID matches a whole host and path and returns the ID each pattern captures.
func pathID(patterns ...string) func(*url.URL) string {
	compiled := regexp.MustCompile(`(?i)^(?:` + strings.Join(patterns, "|") + `)$`)
	return func(link *url.URL) string {
		match := compiled.FindStringSubmatch(hostPath(link))
		if match == nil {
			return ""
		}
		return strings.Join(match[1:], "")
	}
}

func positiveNumber(value string) string {
	number, err := strconv.ParseUint(value, 10, 64)
	if err != nil || number == 0 {
		return ""
	}
	return strconv.FormatUint(number, 10)
}

func numericID(id string) (string, string) { return sharedTree, positiveNumber(id) }

func patternID(pattern string) func(string) (string, string) {
	compiled := regexp.MustCompile(pattern)
	return func(id string) (string, string) { return sharedTree, compiled.FindString(strings.ToUpper(id)) }
}

func ancestryID(id string) (string, string) {
	parts := strings.Split(id, ":")
	if len(parts) != 3 {
		return "", ""
	}
	tree := ""
	if positiveNumber(parts[2]) != "" {
		tree = parts[2]
	}
	for _, part := range parts {
		if positiveNumber(part) == "" {
			return tree, ""
		}
	}
	return tree, id
}

// TreeShare keys number the people of an Ancestry member tree in namespace 1030.
func ancestryURL(link *url.URL) string {
	match := ancestryProfile.FindStringSubmatch(hostPath(link))
	if match == nil {
		return ""
	}
	return match[2] + ":1030:" + match[1]
}

// WikiTree writes spaces as underscores and starts every ID with a capital.
// A colon marks another page type, such as Space:.
func wikiTreeID(id string) (string, string) {
	id = strings.ReplaceAll(norm.NFC.String(id), " ", "_")
	if !wikiTreeProfile.MatchString(id) {
		return sharedTree, ""
	}
	letters := []rune(id)
	letters[0] = unicode.ToUpper(letters[0])
	return sharedTree, string(letters)
}

func weRelateID(id string) (string, string) {
	return sharedTree, weRelatePerson.FindString(strings.ReplaceAll(norm.NFC.String(id), " ", "_"))
}

// Older MyHeritage links number the site and tree; newer ones replace both
// with a token. https://samwilson.id.au/MyHeritage_URLs
func myHeritageID(id string) (string, string) {
	id = strings.ToUpper(id)
	for _, pattern := range []*regexp.Regexp{myHeritageNumbered, myHeritageToken} {
		if match := pattern.FindStringSubmatch(id); match != nil {
			return match[1], id
		}
	}
	return "", ""
}

func geneanetID(id string) (string, string) {
	parsed, err := url.Parse(id)
	if err != nil {
		return "", ""
	}
	return strings.Trim(parsed.Path, "/"), geneanetURL(parsed)
}

// GeneWeb identifies a person within a named tree by p, n and an occurrence
// number for homonyms. https://geneweb.tuxfamily.org/wiki/gwd
func geneanetURL(link *url.URL) string {
	if hostPath(link) != "gw.geneanet.org"+link.Path || link.Fragment != "" || !geneanetTree.MatchString(link.Path) {
		return ""
	}
	query, err := url.ParseQuery(link.RawQuery)
	if err != nil || !geneanetName(query["p"]) || !geneanetName(query["n"]) {
		return ""
	}
	query.Del("lang") // The display language does not identify the person.
	if occurrence, hasOccurrence := query["oc"]; hasOccurrence {
		if len(query) != 3 || len(occurrence) != 1 {
			return ""
		}
		if occurrence[0] != "" {
			value, err := strconv.ParseUint(occurrence[0], 10, 64)
			if err != nil {
				return ""
			}
			query.Set("oc", strconv.FormatUint(value, 10))
		}
	} else if len(query) != 2 {
		return ""
	}
	canonical := url.URL{Scheme: "https", Host: "gw.geneanet.org", Path: strings.TrimSuffix(link.Path, "/"), RawQuery: query.Encode()}
	return canonical.String()
}

func geneanetName(values []string) bool {
	return len(values) == 1 && strings.TrimSpace(values[0]) != "" && !strings.ContainsFunc(values[0], unicode.IsControl)
}

func nosOriginesURL(link *url.URL) string {
	ids := link.Query()["pid"]
	if !strings.EqualFold(hostPath(link), "nosorigines.qc.ca/genealogiequebec.aspx") || len(ids) != 1 {
		return ""
	}
	return ids[0]
}
