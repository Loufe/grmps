package endpoint

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// NameFormats returns tree-specific formats only. These stable Gramps 6 format
// identifiers are defined in gramps.gen.lib.Name and gramps.gen.display.name.
// Templates/localized labels and the server-wide default are not advertised.
func NameFormats(ctx context.Context, client *gramps.Client) ([]resource.Object, error) {
	custom, err := resource.ReadJSON[[]resource.Object](ctx, client, "name-formats/", nil, "invalid native name-format catalog")
	if err != nil {
		return nil, err
	}
	formats := []resource.Object{}
	for _, builtin := range []struct {
		number int
		name   string
		active bool
	}{
		{0, "Default (server Gramps preferences)", true}, {1, "Surname, Given Suffix", true},
		{2, "Given Surname Suffix", true}, {3, "Patronymic, Given (deprecated)", false},
		{4, "Given", true}, {5, "Main Surnames, Given Patronymic Suffix Prefix", true},
	} {
		formats = append(formats, resource.Object{"number": json.Number(strconv.Itoa(builtin.number)), "name": builtin.name, "active": builtin.active, "origin": "Gramps 6 built-in identifier"})
	}
	seen := map[string]bool{}
	for _, format := range custom {
		number, err := strconv.Atoi(format.Str("number"))
		if err != nil || seen[format.Str("number")] {
			return nil, errors.New("invalid or duplicate native name-format identifier")
		}
		if _, ok := format["active"].(bool); !ok {
			return nil, errors.New("native name format omitted active status")
		}
		seen[format.Str("number")] = true
		format["origin"] = "native tree catalog"
		index := slices.IndexFunc(formats, func(value resource.Object) bool { return value.Str("number") == strconv.Itoa(number) })
		if index >= 0 {
			formats[index] = format
		} else {
			formats = append(formats, format)
		}
	}
	slices.SortFunc(formats, func(a, b resource.Object) int {
		x, _ := strconv.Atoi(a.Str("number"))
		y, _ := strconv.Atoi(b.Str("number"))
		return cmp.Compare(x, y)
	})
	return formats, nil
}

func NameFormat(formats []resource.Object, number int) (resource.Object, error) {
	for _, format := range formats {
		if format.Str("number") == strconv.Itoa(number) {
			return format, nil
		}
	}
	return nil, fmt.Errorf("name format %d is not installed; inspect names formats list", number)
}

func NameGroupSegment(value string) error {
	if !resource.PathSegment(value, "\x00\r\n") {
		return errors.New("surname/group must be nonempty and representable by the native single-path-segment endpoint")
	}
	return nil
}

func NameGroups(ctx context.Context, client *gramps.Client) ([]resource.Object, error) {
	groups, err := resource.ReadJSON[[]resource.Object](ctx, client, "name-groups/", nil, "invalid native surname-group catalog")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, group := range groups {
		if group.Str("surname") == "" || group.Str("group") == "" || seen[group.Str("surname")] {
			return nil, errors.New("invalid or duplicate native surname-group mapping")
		}
		seen[group.Str("surname")] = true
	}
	slices.SortFunc(groups, func(a, b resource.Object) int { return strings.Compare(a.Str("surname"), b.Str("surname")) })
	return groups, nil
}

func NameGroup(ctx context.Context, client *gramps.Client, surname string) (resource.Object, error) {
	if err := NameGroupSegment(surname); err != nil {
		return nil, err
	}
	response, err := client.Get(ctx, "name-groups/"+url.PathEscape(surname), nil)
	if err != nil {
		return nil, err
	}
	var group resource.Object
	if jsoninput.Decode(response.Body, &group) != nil || group.Str("surname") != surname || group.Str("group") == "" {
		return nil, errors.New("invalid native surname-group mapping")
	}
	return group, nil
}

type NameSettings struct {
	Selector string
	Format   *int
	Group    *string
}

func (settings NameSettings) Validate() error {
	if settings.Selector != "primary" {
		if index, err := strconv.Atoi(settings.Selector); err != nil || index < 0 {
			return errors.New("--name requires primary or a nonnegative alternate-name index")
		}
	}
	if settings.Format == nil && settings.Group == nil {
		return errors.New("provide --format-number, --group-as or --clear-group")
	}
	return nil
}

func EditNameSettings(person resource.Object, settings NameSettings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	var name resource.Object
	var err error
	if settings.Selector == "primary" {
		name, _, err = person.ObjectField("primary_name")
	} else {
		index, _ := strconv.Atoi(settings.Selector)
		names, _, fieldErr := person.ObjectsField("alternate_names")
		if fieldErr != nil {
			return fieldErr
		}
		if index >= len(names) {
			return errors.New("alternate-name index is out of range")
		}
		name = names[index]
	}
	if err != nil {
		return err
	}
	if name == nil {
		return errors.New("selected native name is absent")
	}
	if settings.Format != nil {
		name["display_as"] = json.Number(strconv.Itoa(*settings.Format))
	}
	if settings.Group != nil {
		name["group_as"] = *settings.Group
	}
	return nil
}
