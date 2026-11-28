package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/taufinity/cli/internal/api"
	"github.com/taufinity/cli/internal/auth"
	"github.com/taufinity/cli/internal/config"
)

var orgCmd = &cobra.Command{
	Use:   "org",
	Short: "Organisaties bekijken en wisselen",
	Long: `Met org beheer je in welke organisatie de CLI werkt.

  taufinity org list        toon je organisaties met de status die Studio meldt
                            (approved, pending of rejected)
  taufinity org use <id>    werk voortaan in die organisatie (id of naam)

Previews en renders worden door Studio geweigerd als de organisatie niet
goedgekeurd (approved) is. Kies dan een andere met 'taufinity org use'.`,
}

var orgListCmd = &cobra.Command{
	Use:   "list",
	Short: "Toon je organisaties en hun status",
	RunE:  runOrgList,
}

var orgUseCmd = &cobra.Command{
	Use:   "use <id of naam>",
	Short: "Werk voortaan in deze organisatie",
	Long: `Zoekt de organisatie op (id, of naam zonder hoofdletter-gevoeligheid) en bewaart
haar als standaard, net als 'taufinity config set org <id>'.

Meldt Studio een andere status dan approved, dan krijg je daar een waarschuwing
bij: previews en renders worden dan geweigerd.`,
	Args: cobra.ExactArgs(1),
	RunE: runOrgUse,
}

func init() {
	rootCmd.AddCommand(orgCmd)
	orgCmd.AddCommand(orgListCmd)
	orgCmd.AddCommand(orgUseCmd)
}

// orgEntry is one organisation as GET /api/organizations returns it. Status is
// Studio's own word (approved, pending, rejected); the CLI never computes it.
type orgEntry struct {
	ID     int    `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

// fetchOrgs asks Studio for the organisations of the logged-in user.
func fetchOrgs(ctx context.Context, client *api.Client) ([]orgEntry, []byte, error) {
	resp, err := client.GetWithAuth(ctx, "/api/organizations")
	if err != nil {
		return nil, nil, fmt.Errorf("organisaties ophalen: %w", err)
	}
	if !resp.IsSuccess() {
		return nil, nil, fmt.Errorf("organisaties ophalen mislukt (HTTP %d): %s", resp.StatusCode, serverErrorText(resp.Body))
	}
	var orgs []orgEntry
	if err := json.Unmarshal(resp.Body, &orgs); err != nil {
		return nil, nil, fmt.Errorf("organisaties lezen: %w", err)
	}
	return orgs, resp.Body, nil
}

func newOrgClient() *api.Client {
	client := api.New(GetAPIURL())
	client.SetDebug(IsDebug())
	return client
}

func runOrgList(cmd *cobra.Command, args []string) error {
	if !auth.HasCredentials() {
		return fmt.Errorf("niet ingelogd: gebruik 'taufinity auth login'")
	}
	orgs, raw, err := fetchOrgs(context.Background(), newOrgClient())
	if err != nil {
		return err
	}
	if GetFormat() == "json" {
		fmt.Println(string(raw))
		return nil
	}
	if len(orgs) == 0 {
		PrintLn("Geen organisaties gevonden.")
		return nil
	}
	writeOrgTable(os.Stdout, orgs, GetOrg())
	return nil
}

// writeOrgTable prints the organisations with Studio's status and the marker
// of the current one, and ends with how to switch.
func writeOrgTable(w io.Writer, orgs []orgEntry, current string) {
	fmt.Fprintf(w, "%-6s  %-40s  %-9s  %s\n", "ID", "NAAM", "STATUS", "")
	fmt.Fprintf(w, "%-6s  %-40s  %-9s  %s\n", "------", strings.Repeat("-", 40), "---------", "")
	for _, org := range orgs {
		marker := ""
		if strconv.Itoa(org.ID) == current {
			marker = "(actief)"
		}
		fmt.Fprintf(w, "%-6d  %-40s  %-9s  %s\n", org.ID, org.Name, org.Status, marker)
	}
	fmt.Fprintln(w, "Wisselen: taufinity org use <id>")
}

func runOrgUse(cmd *cobra.Command, args []string) error {
	if !auth.HasCredentials() {
		return fmt.Errorf("niet ingelogd: gebruik 'taufinity auth login'")
	}
	orgs, _, err := fetchOrgs(context.Background(), newOrgClient())
	if err != nil {
		return err
	}
	return useOrg(os.Stdout, orgs, args[0])
}

// useOrg looks arg up (id exact, or name case-insensitive), stores it like
// `config set org` and reports what Studio says about its status.
func useOrg(w io.Writer, orgs []orgEntry, arg string) error {
	arg = strings.TrimSpace(arg)
	var matches []orgEntry
	for _, o := range orgs {
		if strconv.Itoa(o.ID) == arg {
			matches = []orgEntry{o}
			break
		}
	}
	if len(matches) == 0 {
		for _, o := range orgs {
			if strings.EqualFold(o.Name, arg) {
				matches = append(matches, o)
			}
		}
	}
	switch len(matches) {
	case 0:
		var b strings.Builder
		fmt.Fprintf(&b, "Organisatie %q niet gevonden. Je organisaties:\n", arg)
		writeOrgTable(&b, orgs, GetOrg())
		return fmt.Errorf("%s", strings.TrimRight(b.String(), "\n"))
	case 1:
	default:
		var b strings.Builder
		fmt.Fprintf(&b, "De naam %q komt meerdere keren voor, kies met het id:\n", arg)
		for _, o := range matches {
			fmt.Fprintf(&b, "  %d  %s  (%s)\n", o.ID, o.Name, o.Status)
		}
		return fmt.Errorf("%s", strings.TrimRight(b.String(), "\n"))
	}

	org := matches[0]
	id := strconv.Itoa(org.ID)
	if err := config.Set("org", id); err != nil {
		return err
	}
	fmt.Fprintf(w, "Je werkt nu in %s (%s).\n", org.Name, id)
	if org.Status != "approved" {
		fmt.Fprintf(w, "Let op: Studio meldt status %s; previews en renders worden geweigerd.\n", org.Status)
	}
	return nil
}

// reportLoginOrg tells which organisation a fresh login is bound to, with the
// status Studio returns. It only presents: when that status is not approved
// it lists the alternatives, and the user picks with `org use`. The login
// carries the organisation's name only, so it is matched by name; no (or no
// single) match prints nothing rather than a guess.
func reportLoginOrg(w io.Writer, orgs []orgEntry, loginOrgName string) {
	var bound []orgEntry
	for _, o := range orgs {
		if loginOrgName != "" && strings.EqualFold(o.Name, loginOrgName) {
			bound = append(bound, o)
		}
	}
	if len(bound) != 1 {
		return
	}
	o := bound[0]
	fmt.Fprintf(w, "Je werkt in %s (%d), status %s.\n", o.Name, o.ID, o.Status)
	if o.Status != "approved" {
		fmt.Fprintln(w, "Deze organisatie is niet goedgekeurd. Kies een andere met: taufinity org use <id>")
		writeOrgTable(w, orgs, strconv.Itoa(o.ID))
	}
}
