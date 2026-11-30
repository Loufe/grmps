package endpoint

import (
	"context"
	"errors"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

const CalendarTokenPath = "users/-/access-tokens/anniversaries_ics/"

type CalendarCredential struct {
	Version int    `json:"version"`
	Server  string `json:"server"`
	Tree    string `json:"tree"`
	User    string `json:"user"`
	Scope   string `json:"scope"`
	Token   string `json:"token"`
}

func CalendarTokenStatus(ctx context.Context, client *gramps.Client) (bool, error) {
	status, err := resource.ReadJSON[resource.Object](ctx, client, CalendarTokenPath, nil, "invalid native calendar token status")
	if err != nil {
		return false, CredentialRequestError(err)
	}
	active, ok := status["active"].(bool)
	if !ok {
		return false, errors.New("native calendar token status omitted active")
	}
	return active, nil
}

// ParseCalendarCredential validates a credential saved by anniversaries token
// create without contacting a server. Raw tokens are refused: only a saved
// credential records the tree its feed reads.
func ParseCalendarCredential(data []byte) (CalendarCredential, error) {
	var credential CalendarCredential
	if jsoninput.DecodeStrict(data, &credential) != nil || credential.Version != 1 || credential.Scope != "anniversaries_ics" || credential.Token == "" || credential.Server == "" || credential.Tree == "" || credential.User == "" {
		return CalendarCredential{}, errors.New("--token requires the private credential file saved by anniversaries token create; raw calendar tokens are refused")
	}
	return credential, nil
}

// ResolveCalendarCredential checks a saved credential against the active
// account, server and tree before returning the feed token.
func ResolveCalendarCredential(ctx context.Context, client *gramps.Client, data []byte) (token, server, tree string, err error) {
	credential, err := ParseCalendarCredential(data)
	if err != nil {
		return "", "", "", err
	}
	server, tree, err = Binding(ctx, client)
	if err != nil {
		return "", "", "", CredentialRequestError(err)
	}
	user, err := CurrentUser(ctx, client)
	if err != nil {
		return "", "", "", CredentialRequestError(err)
	}
	if credential.Server != server || credential.Tree != tree || credential.User != user.Str("name") {
		return "", "", "", errors.New("calendar credential binding differs from the active account/server/tree")
	}
	return credential.Token, server, tree, nil
}
