package commands

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/taufinity/cli/internal/config"
	"github.com/taufinity/cli/internal/fsutil"
)

const (
	bannerStateDir  = ".taufinity"
	bannerKeyFile   = "preview.json"
	bannerKeyLength = 22
	bannerKeyChars  = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-"
)

var bannerKeyRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`) // the server refuses longer keys

type bannerKeyDoc struct {
	TemplateKey string `json:"template_key"`
	// Folder says which folder the key belongs to, as a hash of its real path
	// (no path or user name is stored, since the file may be committed). A
	// preview session is paid per template folder: a copied folder brings this
	// file along, sees a different hash and gets a key, and a session, of its
	// own. Moving a folder does the same. Decided by the owner, 13 Nov 2026.
	Folder string `json:"folder,omitempty"`
	// RenderConfirmed is set once the user confirmed that a real render costs
	// credits. It lives here, per template folder, and not in the browser: the
	// page origin changes with the port, which differs every run.
	RenderConfirmed bool `json:"render_confirmed,omitempty"`
	// Org is the organisation last chosen for this folder with --org or
	// TAUFINITY_ORG, so a next run needs no choice. See previewOrgFor.
	Org *bannerOrgChoice `json:"org,omitempty"`
}

// bannerOrgChoice is a remembered organisation. The id only means something on
// the Studio it was chosen for. Default is the general choice (`org use`) at
// that moment: once that changes, the person chose again, and later, so the
// remembered one no longer counts.
type bannerOrgChoice struct {
	ID      string `json:"id"`
	Server  string `json:"server"`
	Default string `json:"default,omitempty"`
}

// bannerFolderID is the hash of a folder's real path, symlinks resolved.
func bannerFolderID(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	sum := sha256.Sum256([]byte("taufinity-preview-folder\x00" + abs))
	return hex.EncodeToString(sum[:16]), nil
}

func newBannerKey() (string, error) {
	b := make([]byte, bannerKeyLength)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = bannerKeyChars[int(b[i])%len(bannerKeyChars)] // 64 chars: no modulo bias
	}
	return string(b), nil
}

// templateKeyFor returns the template key of a folder, creating
// <dir>/.taufinity/preview.json on first use. The key is random and holds no
// secret; it is never part of the template ZIP.
func templateKeyFor(dir string) (string, error) {
	path := filepath.Join(dir, bannerStateDir, bannerKeyFile)
	folder, err := bannerFolderID(dir)
	if err != nil {
		return "", err
	}
	if err := ignoreBannerStateDir(dir); err != nil {
		return "", err
	}
	for attempt := 0; attempt < 5; attempt++ {
		if raw, err := os.ReadFile(path); err == nil {
			var doc bannerKeyDoc
			if json.Unmarshal(raw, &doc) != nil || !bannerKeyRE.MatchString(doc.TemplateKey) {
				return "", fmt.Errorf("%s is onleesbaar; verwijder het bestand om een nieuwe sleutel te maken", path)
			}
			switch doc.Folder {
			case folder:
				return doc.TemplateKey, nil
			case "":
				// written before keys were bound to a folder: this folder keeps it
				if err := replaceBannerKey(path, bannerKeyDoc{TemplateKey: doc.TemplateKey, Folder: folder}); err != nil {
					return "", err
				}
			default:
				// a copy (or a moved folder): its own key, its own session
				key, err := newBannerKey()
				if err != nil {
					return "", err
				}
				if err := replaceBannerKey(path, bannerKeyDoc{TemplateKey: key, Folder: folder}); err != nil {
					return "", err
				}
			}
			continue // read back what is on disk now: another CLI may have written first
		} else if !os.IsNotExist(err) {
			return "", err
		}
		key, err := newBannerKey()
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", err
		}
		created, err := publishBannerKey(path, bannerKeyDoc{TemplateKey: key, Folder: folder})
		if err != nil {
			return "", err
		}
		if created {
			return key, nil
		}
		// another CLI was first: read its key on the next round
	}
	return "", fmt.Errorf("%s kon niet worden aangemaakt: een ander proces schrijft er ook naar", path)
}

// ignoreBannerStateDir keeps .taufinity/ out of git with a .gitignore of its
// own. The key is bound to a folder on one machine, so a committed key file
// would be rewritten by every other checkout and teammate.
func ignoreBannerStateDir(dir string) error {
	state := filepath.Join(dir, bannerStateDir)
	if err := os.MkdirAll(state, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(state, ".gitignore"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	_, werr := f.WriteString("*\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// publishBannerKey writes the key file atomically and without ever replacing
// an existing one: the content goes to a temp file (created with O_EXCL) in the
// same folder, which is then hard-linked to its final name. link(2) fails when
// the name exists, so of two CLIs starting at once exactly one wins, and a
// reader never sees a half-written file. created is false when another process
// was first. Where hard links are not supported it falls back to rename.
func publishBannerKey(path string, doc bannerKeyDoc) (created bool, err error) {
	tmp, err := writeBannerKeyTemp(path, doc)
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp)
	if err := os.Link(tmp, path); err != nil {
		if os.IsExist(err) {
			return false, nil
		}
		// no hard links on this filesystem: rename (still atomic, last writer wins)
		if _, statErr := os.Stat(path); statErr == nil {
			return false, nil
		}
		if rerr := fsutil.ReplaceFile(tmp, path); rerr != nil {
			return false, rerr
		}
	}
	return true, nil
}

// replaceBannerKey overwrites the key file atomically (temp file, then rename),
// so a reader sees the old file or the new one, never half of either.
func replaceBannerKey(path string, doc bannerKeyDoc) error {
	tmp, err := writeBannerKeyTemp(path, doc)
	if err != nil {
		return err
	}
	if err := fsutil.ReplaceFile(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// writeBannerKeyTemp writes doc to a new temp file (O_EXCL) next to path.
func writeBannerKeyTemp(path string, doc bannerKeyDoc) (string, error) {
	raw, _ := json.MarshalIndent(doc, "", "  ")
	raw = append(raw, '\n')
	var tmp string
	for i := 0; ; i++ {
		suffix := make([]byte, 6)
		if _, err := rand.Read(suffix); err != nil {
			return "", err
		}
		tmp = fmt.Sprintf("%s.tmp-%x", path, suffix)
		f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			if os.IsExist(err) && i < 5 {
				continue
			}
			return "", err
		}
		_, werr := f.Write(raw)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			os.Remove(tmp)
			return "", werr
		}
		break
	}
	return tmp, nil
}

// readRenderConfirmed says whether the user confirmed real renders for this
// template folder. A copied or moved folder gets a fresh file (see
// templateKeyFor) and so starts unconfirmed.
func readRenderConfirmed(dir string) (bool, error) {
	if _, err := templateKeyFor(dir); err != nil {
		return false, err
	}
	doc, err := readBannerKeyDoc(dir)
	if err != nil {
		return false, err
	}
	return doc.RenderConfirmed, nil
}

// writeRenderConfirmed remembers the confirmation, keeping the template key and
// the folder as they are.
func writeRenderConfirmed(dir string) error {
	if _, err := templateKeyFor(dir); err != nil {
		return err
	}
	doc, err := readBannerKeyDoc(dir)
	if err != nil {
		return err
	}
	if doc.RenderConfirmed {
		return nil
	}
	doc.RenderConfirmed = true
	return replaceBannerKey(filepath.Join(dir, bannerStateDir, bannerKeyFile), doc)
}

func readBannerKeyDoc(dir string) (bannerKeyDoc, error) {
	var doc bannerKeyDoc
	path := filepath.Join(dir, bannerStateDir, bannerKeyFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		return doc, err
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return doc, fmt.Errorf("%s is onleesbaar", path)
	}
	return doc, nil
}

func savedOrg() string {
	if cfg == nil {
		return ""
	}
	return cfg.Org
}

// previewOrgFor is the organisation a preview of dir runs in: --org, then
// TAUFINITY_ORG, then the one remembered for this folder, then `org use`. Empty
// means the organisation of the login. remembered is true for the folder's own.
// It only reads: nothing is written before Studio accepted the choice.
func previewOrgFor(dir string) (org string, remembered bool) {
	switch orgSource() {
	case "--org", "TAUFINITY_ORG":
		return GetOrg(), false
	}
	doc, err := readBannerKeyDoc(dir)
	if err != nil || doc.Org == nil || !config.OrgIDPattern.MatchString(doc.Org.ID) {
		return GetOrg(), false
	}
	// A copied folder brings the file along; its choice is not this folder's.
	folder, err := bannerFolderID(dir)
	if err != nil || doc.Folder != folder || doc.Org.Server != GetAPIURL() || doc.Org.Default != savedOrg() {
		return GetOrg(), false
	}
	return doc.Org.ID, true
}

// rememberPreviewOrg keeps org for the next run in this folder; "" forgets it.
// changed is false when the file already said so.
func rememberPreviewOrg(dir, org string) (changed bool, err error) {
	if _, err := templateKeyFor(dir); err != nil {
		return false, err
	}
	doc, err := readBannerKeyDoc(dir)
	if err != nil {
		return false, err
	}
	var want *bannerOrgChoice
	if org != "" {
		want = &bannerOrgChoice{ID: org, Server: GetAPIURL(), Default: savedOrg()}
	}
	if (doc.Org == nil && want == nil) || (doc.Org != nil && want != nil && *doc.Org == *want) {
		return false, nil
	}
	doc.Org = want
	return true, replaceBannerKey(filepath.Join(dir, bannerStateDir, bannerKeyFile), doc)
}
