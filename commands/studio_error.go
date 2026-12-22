package commands

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// orgRefusedError is a refusal of the organisation itself: not approved, or
// not one of this person's. Choosing the same one again cannot work.
type orgRefusedError struct{ msg string }

func (e *orgRefusedError) Error() string { return e.msg }

// studioAccessError turns Studio's answer to a refused request into one Dutch
// message. The server decides why a request is refused (its "code"); the CLI
// only presents it. A 413 goes through bannerHTTPErrorText unchanged, so the
// answer-limit rule stays in one place.
func studioAccessError(status int, body []byte, orgID string) error {
	var e struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(body, &e)
	text := serverErrorText(body)
	orgID = orgLabel(orgID)

	switch e.Code {
	case "org_rejected", "org_pending":
		return &orgRefusedError{fmt.Sprintf("Je organisatie (%s) is niet goedgekeurd door Taufinity Studio: %s. "+
			"Kies een andere organisatie met: taufinity org use <id>  (taufinity org list toont ze)", orgID, text)}
	case "org_not_found":
		return &orgRefusedError{fmt.Sprintf("Organisatie %s bestaat niet of je bent er geen lid van. "+
			"Kies er een met: taufinity org use <id>", orgID)}
	}
	switch status {
	case http.StatusUnauthorized:
		return fmt.Errorf("geen toegang (HTTP %d): log in met 'taufinity auth login'", status)
	case http.StatusForbidden:
		return fmt.Errorf("geen toegang (HTTP %d): %s", status, text)
	}
	return bannerHTTPErrorText(status, body)
}

// orgLabel names the organisation a request ran in; without --org or a config
// value the server picks it from the login.
func orgLabel(orgID string) string {
	if orgID == "" {
		return "van je login"
	}
	return orgID
}
