package distribution

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/tasks"
)

// Scaffold writes the files of a new distribution: the brand, the defaults,
// and what builds its image. cairn is the version that runs.
func Scaffold(b brand.Brand, def Defaults, cairn string) (map[string][]byte, error) {
	if b.Name == "" {
		b.Name = brand.DefaultName
	}
	if err := b.Validate(); err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	d := Distribution{Format: FormatVersion, ID: slug(b.Name), Name: b.Name, Version: "1.0.0", Defaults: def}
	d.Brand.Color = b.Color
	image := func(name string, i *brand.Image) string {
		if i == nil {
			return ""
		}
		if name += ".svg"; i.Type == brand.PNG {
			name = strings.TrimSuffix(name, ".svg") + ".png"
		}
		files[name] = i.Data
		return name
	}
	d.Brand.Logo, d.Brand.Icon = image("logo", b.Logo), image("icon", b.Icon)
	if b.Logo != nil {
		d.Brand.LogoDark = image("logo-dark", b.LogoDark)
	}
	fonts := func(name string, list []brand.Font) (out []Font) {
		for i, f := range list {
			file := fmt.Sprintf("fonts/%s-%d.woff2", name, i+1)
			files[file] = f.Data
			out = append(out, Font{File: file, Weight: f.Weight})
		}
		return out
	}
	d.Brand.Fonts = Fonts{Title: fonts("title", b.Fonts.Title), Text: fonts("text", b.Fonts.Text), Mono: fonts("mono", b.Fonts.Mono)}
	// Without a released version, the image is built from the sources.
	base, how := "cairn:dev", "# cairn:dev se construit dans le dépôt de Cairn : docker build -t cairn:dev .\n"
	if v, err := extension.ParseSemver(strings.TrimPrefix(cairn, "v")); err == nil {
		base, how = "ghcr.io/kenyrb974/cairn:"+v.String(), ""
		next := extension.Semver{Major: v.Major + 1}
		if v.Major == 0 {
			next = extension.Semver{Minor: v.Minor + 1}
		}
		d.Cairn = ">=" + v.String() + ", <" + next.String()
	}
	raw, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return nil, err
	}
	files[File] = append(raw, '\n')
	files["Dockerfile"] = fmt.Appendf(nil, dockerfile, how, base)
	files[".dockerignore"] = []byte(".git\n.dockerignore\nDockerfile\nLISEZMOI.md\n")
	files["LISEZMOI.md"] = fmt.Appendf(nil, readme, strings.ReplaceAll(b.Name, "\n", " "), d.ID)
	return files, nil
}

// DefaultTasks keeps what suits another installation: no overdue policy,
// which names customers of this one, and no folder of this machine.
func DefaultTasks(c *tasks.Config) (json.RawMessage, error) {
	if c == nil {
		return nil, nil
	}
	cp := *c
	cp.Overdue, cp.ReportsDir = nil, ""
	return json.Marshal(cp)
}

// slug makes an id from a name: "Mon Hébergeur" gives "mon-hebergeur".
func slug(name string) string {
	var sb strings.Builder
	for _, r := range strings.ToLower(name) {
		if i := strings.IndexRune("àâäéèêëîïôöùûüç", r); i >= 0 {
			r = rune("aaaeeeeiioouuuc"[len([]rune("àâäéèêëîïôöùûüç"[:i]))])
		}
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			sb.WriteRune(r)
		} else if s := sb.String(); s != "" && !strings.HasSuffix(s, "-") {
			sb.WriteByte('-')
		}
	}
	s := sb.String()
	if len(s) > 40 {
		s = s[:40]
	}
	if s = strings.Trim(s, "-"); s == "" {
		return "cairn"
	}
	return s
}

const dockerfile = `# Image de cette distribution : le Cairn public, et ce dossier.
# Pour passer à une version plus récente de Cairn, change la ligne ARG.
%sARG CAIRN_IMAGE=%s
FROM ${CAIRN_IMAGE}
COPY . /usr/share/cairn/distribution
ENV CAIRN_DISTRIBUTION=/usr/share/cairn/distribution
# La construction échoue si un fichier manque ou ne convient pas.
RUN ["/usr/local/bin/cairn", "distribution", "check", "/usr/share/cairn/distribution"]
CMD ["web", "-listen", "0.0.0.0:8080", "-tls-proxy"]
`

const readme = `# %s

Distribution de Cairn : le Cairn public, avec notre nom, nos couleurs, nos extensions et nos réglages par défaut.
Aucun secret ne va dans ce dossier.

Vérifier après chaque changement :

    cairn distribution check .

Construire l'image, puis l'utiliser à la place de celle de Cairn dans compose.yaml :

    docker build -t %s .

Sans Docker : copie ce dossier sur le serveur et donne son chemin à Cairn avec la variable CAIRN_DISTRIBUTION.

Guide complet : docs/DISTRIBUTION.md dans le dépôt de Cairn.
Cairn est sous licence Apache 2.0 : garde ses fichiers LICENSE et NOTICE si tu redistribues l'image.
`
