package commands

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/taufinity/cli/internal/api"
	"github.com/taufinity/cli/internal/auth"
	"github.com/taufinity/cli/internal/buildinfo"
	"github.com/taufinity/cli/internal/updatecheck"
)

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Controleer je installatie en inlog in één blok",
	Long: `Doctor controleert de CLI en toont het resultaat als één blok dat je in een
supportchat kunt plakken.

Het blok toont de CLI-versie en of er een nieuwere release is, je besturingssysteem,
de API-URL, je login (e-mailadres, geldigheid van het toegangstoken en of er een
verversingstoken is), je huidige organisatie met de status die Studio meldt en of
Studio antwoordt. Er komt nooit een token in de uitvoer.

Elke regel begint met OK of met FIX en een korte aanwijzing. Het afsluitcijfer is 0
als alles OK is en anders 1.`,
	Args: cobra.NoArgs,
	RunE: runDoctor,
}

func init() {
	rootCmd.AddCommand(doctorCmd)
}

// doctorInput is everything the report needs, gathered before it is written.
type doctorInput struct {
	Info       buildinfo.Info
	Latest     string // latest release tag; "" when GitHub could not be asked
	GOOS       string
	GOARCH     string
	APIURL     string
	OrgSetting string            // the organisation id set by --org, TAUFINITY_ORG or config
	Creds      *auth.Credentials // nil: not logged in
	Now        time.Time
	Reachable  error // nil: Studio answers
	Orgs       []orgEntry
	OrgsErr    error
}

func runDoctor(cmd *cobra.Command, args []string) error {
	ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
	defer cancel()
	in := gatherDoctor(ctx, newOrgClient(), buildinfo.FromBuildtime(Version, GitCommit, BuildTime), updatecheck.FetchLatest)
	if !writeDoctor(os.Stdout, in) {
		return &ExitError{Code: 1, Printed: true}
	}
	return nil
}

// gatherDoctor asks the outside world; writeDoctor only presents.
func gatherDoctor(ctx context.Context, client *api.Client, info buildinfo.Info, latest func(context.Context) (string, error)) doctorInput {
	in := doctorInput{
		Info: info, GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		APIURL: GetAPIURL(), OrgSetting: GetOrg(), Now: time.Now(),
	}
	if tag, err := latest(ctx); err == nil {
		in.Latest = tag
	}
	if creds, err := auth.LoadCredentialsFor(in.APIURL); err == nil {
		in.Creds = creds
	}
	in.Reachable = pingStudio(ctx, in.APIURL)
	if in.Creds != nil && in.Reachable == nil {
		in.Orgs, _, in.OrgsErr = fetchOrgs(ctx, client)
	}
	return in
}

// pingStudio reports whether Studio answers at all; the status code is not
// judged, a 401 or 404 still means the server is there.
func pingStudio(ctx context.Context, apiURL string) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(apiURL, "/")+"/", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	return nil
}

// writeDoctor prints the block and reports whether every line is OK.
func writeDoctor(w io.Writer, in doctorInput) bool {
	allOK := true
	line := func(ok bool, label, text string) {
		tag := "OK  "
		if !ok {
			tag = "FIX "
			allOK = false
		}
		fmt.Fprintf(w, "%s %-13s %s\n", tag, label+":", text)
	}

	// Version.
	switch {
	case in.Latest == "":
		line(true, "Versie", in.Info.Version+" (laatste release niet op te vragen)")
	case updatecheck.IsNewerVersion(in.Info.Version, in.Latest):
		line(false, "Versie", fmt.Sprintf("%s, nieuwere release %s beschikbaar: taufinity update", in.Info.Version, in.Latest))
	default:
		line(true, "Versie", in.Info.Version+" (laatste release: "+in.Latest+")")
	}
	line(true, "Systeem", in.GOOS+"/"+in.GOARCH)
	line(true, "API-URL", in.APIURL)

	// Studio.
	if in.Reachable != nil {
		line(false, "Studio", "antwoordt niet ("+in.Reachable.Error()+"): controleer je internetverbinding of VPN")
	} else {
		line(true, "Studio", "antwoordt")
	}

	// Login: email, expiry and presence of a refresh token, never a token.
	if in.Creds == nil {
		line(false, "Login", "niet ingelogd: taufinity auth login")
		line(false, "Organisatie", "onbekend zonder login: taufinity auth login")
		return allOK
	}
	expires := in.Creds.AccessTokenExpiresAt
	if expires.IsZero() {
		expires = in.Creds.ExpiresAt
	}
	refresh := "geen verversingstoken"
	if in.Creds.HasRefreshToken() {
		refresh = "met verversingstoken"
	}
	text := fmt.Sprintf("%s, toegangstoken geldig tot %s, %s", in.Creds.Email, expires.Local().Format("2006-01-02 15:04"), refresh)
	if in.Now.After(expires) && !in.Creds.HasRefreshToken() {
		line(false, "Login", text+": sessie verlopen: taufinity auth login")
	} else {
		line(true, "Login", text)
	}

	// Organisation, with the status Studio returns.
	switch {
	case in.OrgsErr != nil:
		line(false, "Organisatie", "Studio gaf je organisaties niet: "+in.OrgsErr.Error()+": taufinity auth login")
	case in.Reachable != nil:
		line(false, "Organisatie", "niet te controleren zonder Studio")
	default:
		org, found := currentOrg(in)
		switch {
		case !found:
			label := in.OrgSetting
			if label == "" {
				label = in.Creds.OrganizationName
			}
			line(false, "Organisatie", fmt.Sprintf("%q staat niet in je organisaties: taufinity org list", label))
		case org.Status != "approved":
			line(false, "Organisatie", fmt.Sprintf("%s (%d), status %s: organisatie niet goedgekeurd: taufinity org use <id>", org.Name, org.ID, org.Status))
		default:
			line(true, "Organisatie", fmt.Sprintf("%s (%d), status %s", org.Name, org.ID, org.Status))
		}
	}
	return allOK
}

// currentOrg finds the organisation the CLI works in among those Studio
// returned: the one set by id, else the one the login is bound to by name.
func currentOrg(in doctorInput) (orgEntry, bool) {
	for _, o := range in.Orgs {
		if in.OrgSetting != "" && strconv.Itoa(o.ID) == in.OrgSetting {
			return o, true
		}
	}
	if in.OrgSetting == "" {
		for _, o := range in.Orgs {
			if in.Creds.OrganizationName != "" && strings.EqualFold(o.Name, in.Creds.OrganizationName) {
				return o, true
			}
		}
	}
	return orgEntry{}, false
}
