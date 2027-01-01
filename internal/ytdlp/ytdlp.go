// Package ytdlp pilote deux programmes installes par l'utilisateur : yt-dlp
// (lecture d'un lien, telechargement) et ffmpeg (conversion en MP3, seul format
// avec l'AAC que la boite sache lire). Merlinus ne les fournit pas et ne les
// telecharge pas : l'IHM demande leur emplacement.
//
// Les arguments sont toujours passes en liste, jamais a travers un shell, et
// l'URL suit "--" : elle ne peut pas etre prise pour une option.
package ytdlp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// MaxEntrees : nombre maximal de videos listees pour une playlist.
const MaxEntrees = 200

const (
	delaiVersion  = 30 * time.Second // 1er lancement lent : executable auto-extractible, antivirus
	delaiAnalyse  = 2 * time.Minute
	delaiVideo    = 30 * time.Minute
	prefixeProgre = "MERLINUS-PROGRES"
)

var (
	ErrURL         = errors.New("lien invalide")
	ErrPasYtDlp    = errors.New("ce programme n'est pas yt-dlp")
	ErrPasFFmpeg   = errors.New("ce programme n'est pas ffmpeg")
	ErrSansFFprobe = errors.New("ffprobe absent du dossier de ffmpeg")
	ErrVide        = errors.New("aucune video disponible")
	ErrSansAudio   = errors.New("aucun fichier audio produit (direct en cours, ou fichier de plus de 200 Mo)")
)

// Outils : chemins absolus des deux programmes.
type Outils struct {
	YtDlp  string
	FFmpeg string
}

// Entree : une video trouvee derriere un lien.
type Entree struct {
	Cle   string // identite stable "<extracteur>:<id>"
	URL   string
	Titre string
	Duree int // secondes, 0 si inconnue
}

// Analyse : contenu d'un lien.
type Analyse struct {
	Titre    string
	Playlist bool
	Total    int // videos annoncees par la playlist (peut depasser len(Entrees))
	Entrees  []Entree
}

// Phases d'un telechargement.
const (
	PhaseTelechargement = "telechargement"
	PhaseConversion     = "conversion"
)

// Resultat : fichiers produits par Telecharger, dans le dossier demande.
type Resultat struct {
	Audio string // chemin du MP3
	Image string // chemin de la vignette, "" si absente
	Titre string // titre complet, "" si inconnu
}

// ---- verification des outils ----

var reVersionYtDlp = regexp.MustCompile(`^\d{4}\.\d{1,2}\.\d{1,2}[0-9A-Za-z.\-]*$`)

// VersionYtDlp lance "yt-dlp --version" et renvoie le numero annonce.
func VersionYtDlp(ctx context.Context, chemin string) (string, error) {
	ctx, fin := context.WithTimeout(ctx, delaiVersion)
	defer fin()
	var out bytes.Buffer
	if err := executer(ctx, chemin, []string{"--ignore-config", "--version"}, &out); err != nil {
		return "", err
	}
	v := strings.TrimSpace(out.String())
	if !reVersionYtDlp.MatchString(v) {
		return "", ErrPasYtDlp
	}
	return v, nil
}

// VersionFFmpeg lance "ffmpeg -version" et verifie que ffprobe est a cote :
// yt-dlp a besoin des deux et les cherche dans le meme dossier.
func VersionFFmpeg(ctx context.Context, chemin string) (string, error) {
	if nom := strings.TrimSuffix(strings.ToLower(filepath.Base(chemin)), ".exe"); nom != "ffmpeg" {
		return "", ErrPasFFmpeg
	}
	ctx, fin := context.WithTimeout(ctx, delaiVersion)
	defer fin()
	var out bytes.Buffer
	if err := executer(ctx, chemin, []string{"-hide_banner", "-version"}, &out); err != nil {
		return "", err
	}
	v, ok := versionFFmpeg(out.String())
	if !ok {
		return "", ErrPasFFmpeg
	}
	if st, err := os.Stat(filepath.Join(filepath.Dir(chemin), nomExecutable("ffprobe"))); err != nil || st.IsDir() {
		return "", ErrSansFFprobe
	}
	return v, nil
}

// versionFFmpeg lit "ffmpeg version <numero> Copyright...".
func versionFFmpeg(s string) (string, bool) {
	reste, ok := strings.CutPrefix(strings.TrimSpace(s), "ffmpeg version ")
	if !ok {
		return "", false
	}
	f := strings.Fields(reste)
	if len(f) == 0 {
		return "", false
	}
	return f[0], true
}

func nomExecutable(nom string) string {
	if runtime.GOOS == "windows" {
		return nom + ".exe"
	}
	return nom
}

// MoteurJS indique si yt-dlp trouvera un moteur JavaScript (deno, ou node 22 et
// plus) dans le PATH. Conseille pour YouTube, jamais obligatoire : sans lui
// yt-dlp se rabat sur un mode reduit.
func MoteurJS(ctx context.Context) bool {
	if _, err := exec.LookPath("deno"); err == nil {
		return true
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return false
	}
	ctx, fin := context.WithTimeout(ctx, 10*time.Second)
	defer fin()
	var out bytes.Buffer
	if executer(ctx, node, []string{"--version"}, &out) != nil {
		return false
	}
	return nodeSuffisant(out.String())
}

// nodeSuffisant : "v24.3.0" -> vrai a partir de la version 22.
func nodeSuffisant(version string) bool {
	majeur, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(version), "v"), ".")
	n, err := strconv.Atoi(majeur)
	return err == nil && n >= 22
}

// ---- liens ----

var reSansProtocole = regexp.MustCompile(`(?i)^(www\.|m\.youtube\.com/|music\.youtube\.com/|youtube\.com/|youtu\.be/)`)

// NormaliserURL nettoie un lien colle (espaces, guillemets, protocole omis) et
// n'accepte que http et https.
func NormaliserURL(s string) (string, error) {
	s = strings.TrimSpace(strings.Trim(strings.TrimSpace(s), `"'<>`))
	if reSansProtocole.MatchString(s) {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || strings.ContainsAny(s, " \t\r\n") {
		return "", ErrURL
	}
	if p := strings.ToLower(u.Scheme); p != "http" && p != "https" {
		return "", ErrURL
	}
	return s, nil
}

// EstYouTube : lien servi par YouTube (concerne par le moteur JavaScript).
func EstYouTube(lien string) bool {
	u, err := url.Parse(lien)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "youtu.be" || h == "youtube.com" || strings.HasSuffix(h, ".youtube.com")
}

// argsCommuns : la configuration et les extensions personnelles de yt-dlp sont
// ignorees (un --exec ou un -o y changerait le resultat attendu ici).
func argsCommuns() []string {
	return []string{"--ignore-config", "--no-plugin-dirs", "--js-runtimes", "node", "--socket-timeout", "30"}
}

func argsAnalyse(lien string) []string {
	return append(argsCommuns(), "--flat-playlist", "--yes-playlist",
		"--playlist-items", "1:"+strconv.Itoa(MaxEntrees), "--dump-single-json", "--", lien)
}

// argsVolume : options ajoutees a la conversion en MP3, sur demande, pour ramener les
// videos au meme volume (-16 LUFS, niveau courant des podcasts) ; d'origine, il
// varie du simple au double a l'oreille. L'encodeur est impose : si la video
// contient deja du MP3, yt-dlp le copierait, et ffmpeg refuse de filtrer une
// copie. Frequence fixee, car loudnorm travaille en 192 kHz. Un lien direct vers
// un fichier .mp3 n'est pas converti : il garde son volume. La conversion est
// environ quatre fois plus longue.
const argsVolume = "-c:a libmp3lame -af loudnorm=I=-16:TP=-1.5:LRA=11 -ar 48000"

func argsTelechargement(o Outils, lien, dossier string, egaliser bool) []string {
	args := argsCommuns()
	if egaliser {
		args = append(args, "--postprocessor-args", "ExtractAudio+ffmpeg_o:"+argsVolume)
	}
	return append(args,
		"--no-playlist", "--match-filters", "!is_live",
		"--extract-audio", "--audio-format", "mp3",
		"--ffmpeg-location", filepath.Dir(o.FFmpeg),
		"--max-filesize", "200M",
		"--write-thumbnail", "--write-info-json",
		"--newline", "--progress-template",
		"download:"+prefixeProgre+" %(progress.downloaded_bytes)s %(progress.total_bytes)s %(progress.total_bytes_estimate)s",
		// Nom fixe : ni emoji ni caractere special dans les chemins.
		"--paths", dossier, "--output", "audio.%(ext)s", "--", lien)
}

// ---- analyse ----

// infoJSON : champs utiles du JSON de yt-dlp (video, playlist ou entree).
type infoJSON struct {
	Type          string     `json:"_type"`
	ID            string     `json:"id"`
	Titre         string     `json:"title"`
	Extracteur    string     `json:"extractor_key"`
	IEKey         string     `json:"ie_key"`
	URL           string     `json:"url"`
	PageURL       string     `json:"webpage_url"`
	Duree         float64    `json:"duration"`
	Direct        string     `json:"live_status"`
	Disponibilite string     `json:"availability"`
	Total         int        `json:"playlist_count"`
	Entrees       []infoJSON `json:"entries"`
}

// Analyser liste les videos derriere un lien (une seule pour une video simple),
// sans rien telecharger.
func Analyser(ctx context.Context, o Outils, lien string) (Analyse, error) {
	ctx, fin := context.WithTimeout(ctx, delaiAnalyse)
	defer fin()
	var out bytes.Buffer
	if err := executer(ctx, o.YtDlp, argsAnalyse(lien), &out); err != nil {
		return Analyse{}, err
	}
	return decoderAnalyse(out.Bytes(), lien)
}

func decoderAnalyse(data []byte, lien string) (Analyse, error) {
	var j infoJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return Analyse{}, fmt.Errorf("reponse de yt-dlp illisible : %w", err)
	}
	a := Analyse{Titre: j.Titre, Total: 1}
	if j.Type != "playlist" && j.Type != "multi_video" {
		if e, ok := j.entree(lien); ok {
			a.Entrees = []Entree{e}
		}
	} else {
		a.Playlist = true
		a.Total = j.Total
		vus := map[string]bool{}
		collecter(j.Entrees, &a.Entrees, vus)
		a.Total = max(a.Total, len(a.Entrees))
	}
	if len(a.Entrees) == 0 {
		return Analyse{}, ErrVide
	}
	return a, nil
}

// collecter aplatit les playlists imbriquees (une chaine YouTube rend un onglet
// par sous-playlist) et ecarte les doublons.
func collecter(l []infoJSON, out *[]Entree, vus map[string]bool) {
	for _, j := range l {
		if len(j.Entrees) > 0 {
			collecter(j.Entrees, out, vus)
			continue
		}
		e, ok := j.entree("")
		if !ok || vus[e.Cle] || len(*out) >= MaxEntrees {
			continue
		}
		vus[e.Cle] = true
		*out = append(*out, e)
	}
}

// entree convertit une video ; ok = faux si elle n'est pas telechargeable
// (privee, supprimee, direct en cours ou a venir, sous-playlist non developpee).
func (j infoJSON) entree(lien string) (Entree, bool) {
	if j.Type == "playlist" || j.IEKey == "YoutubeTab" {
		return Entree{}, false
	}
	switch j.Direct {
	case "is_live", "is_upcoming", "post_live":
		return Entree{}, false
	}
	switch j.Disponibilite {
	case "private", "premium_only", "subscriber_only", "needs_auth":
		return Entree{}, false
	}
	switch j.Titre {
	case "[Private video]", "[Deleted video]":
		return Entree{}, false
	}
	// Le lien d'origine d'une video seule prime : son champ "url" est l'adresse
	// ephemere du media, pas celle de la page.
	u := lien
	if u == "" {
		u = j.PageURL
	}
	if u == "" {
		u = j.URL
	}
	u, err := NormaliserURL(u)
	if err != nil {
		return Entree{}, false
	}
	ext, id, titre := j.Extracteur, j.ID, strings.TrimSpace(j.Titre)
	if ext == "" {
		ext = j.IEKey
	}
	if id == "" {
		id = u
	}
	if titre == "" {
		titre = id
	}
	return Entree{Cle: ext + ":" + id, URL: u, Titre: titre, Duree: int(j.Duree + 0.5)}, true
}

// ---- telechargement ----

// Telecharger recupere l'audio d'une video en MP3 dans dossier (vide, cree par
// l'appelant), avec sa vignette et ses informations. egaliser ramene l'audio a un
// volume commun (argsVolume). progres recoit la phase et l'avancement (0 a 100,
// -1 si inconnu).
func Telecharger(ctx context.Context, o Outils, lien, dossier string, egaliser bool, progres func(phase string, pct int)) (Resultat, error) {
	ctx, fin := context.WithTimeout(ctx, delaiVideo)
	defer fin()
	suivi := &lignes{fn: func(l string) {
		if progres == nil {
			return
		}
		if pct, ok := lireProgres(l); ok {
			progres(PhaseTelechargement, pct)
		} else if strings.HasPrefix(l, "[ExtractAudio]") {
			progres(PhaseConversion, -1)
		}
	}}
	for essai := 1; ; essai++ {
		err := executer(ctx, o.YtDlp, argsTelechargement(o, lien, dossier, egaliser), suivi)
		if err == nil {
			break
		}
		if essai >= essais403 || !strings.Contains(err.Error(), "HTTP Error 403") {
			return Resultat{}, err
		}
		select {
		case <-ctx.Done():
			return Resultat{}, ctx.Err()
		case <-time.After(pause403):
		}
		if err := vider(dossier); err != nil {
			return Resultat{}, err
		}
	}
	r := Resultat{Audio: filepath.Join(dossier, "audio.mp3")}
	// Code de sortie nul mais rien d'ecrit : video ecartee par --match-filters ou
	// --max-filesize.
	if st, err := os.Stat(r.Audio); err != nil || st.Size() == 0 {
		return Resultat{}, ErrSansAudio
	}
	for _, ext := range []string{"jpg", "jpeg", "png", "webp"} {
		if p := filepath.Join(dossier, "audio."+ext); existe(p) {
			r.Image = p
			break
		}
	}
	if data, err := os.ReadFile(filepath.Join(dossier, "audio.info.json")); err == nil {
		var j infoJSON
		if json.Unmarshal(data, &j) == nil {
			r.Titre = strings.TrimSpace(j.Titre)
		}
	}
	return r, nil
}

// YouTube refuse parfois (403) l'adresse qu'il vient de donner pour l'audio :
// relancer yt-dlp en obtient une autre, ce que ses propres reessais ne font pas.
const essais403 = 3

var pause403 = 3 * time.Second // variable : raccourcie par les tests

// vider efface les fichiers partiels d'un essai manque.
func vider(dossier string) error {
	l, err := os.ReadDir(dossier)
	if err != nil {
		return err
	}
	for _, f := range l {
		if err := os.RemoveAll(filepath.Join(dossier, f.Name())); err != nil {
			return err
		}
	}
	return nil
}

func existe(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// lireProgres lit une ligne du gabarit d'avancement : octets recus, total,
// total estime ("NA" si inconnu).
func lireProgres(l string) (pct int, ok bool) {
	reste, ok := strings.CutPrefix(l, prefixeProgre+" ")
	if !ok {
		return 0, false
	}
	f := strings.Fields(reste)
	if len(f) != 3 {
		return 0, false
	}
	recu, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return -1, true
	}
	for _, t := range f[1:] {
		if total, err := strconv.ParseFloat(t, 64); err == nil && total > 0 {
			return max(0, min(100, int(recu*100/total))), true
		}
	}
	return -1, true
}

// ---- execution ----

// executer lance un programme et ecrit sa sortie standard dans sortie. A
// l'annulation, le programme ET ses descendants sont arretes (yt-dlp.exe se
// relance lui-meme, puis lance ffmpeg). En cas d'echec, l'erreur porte le
// dernier message "ERROR:" du programme.
func executer(ctx context.Context, exe string, args []string, sortie interface{ Write([]byte) (int, error) }) error {
	// Dossier temporaire propre au lancement : yt-dlp.exe s'y extrait (30 Mo) et
	// ne peut pas l'effacer lui-meme s'il est arrete.
	tmp, err := os.MkdirTemp("", "merlinus-outil-*")
	if err != nil {
		return err
	}
	defer effacer(tmp)
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = append(os.Environ(), "TMP="+tmp, "TEMP="+tmp, "TMPDIR="+tmp)
	cmd.Stdout = sortie
	diag := &finTexte{max: 64 << 10}
	cmd.Stderr = diag
	// Descendant qui garderait la sortie ouverte : Wait n'attend pas au-dela.
	cmd.WaitDelay = 5 * time.Second
	err = lancerGroupe(cmd)
	if e := ctx.Err(); e != nil {
		return e
	}
	if err == nil {
		return nil
	}
	if m := messageErreur(diag.String()); m != "" {
		return errors.New(m)
	}
	return err
}

// effacer supprime un dossier temporaire. Sous Windows, les fichiers d'un
// programme tout juste arrete restent verrouilles un instant : on reessaie.
func effacer(dossier string) {
	for range 20 {
		if os.RemoveAll(dossier) == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// messageErreur extrait la derniere ligne "ERROR: ..." de yt-dlp, a defaut la
// derniere ligne non vide. Les octets hors UTF-8 (console Windows) sont
// remplaces.
func messageErreur(s string) string {
	s = strings.ToValidUTF8(s, "?")
	derniere := ""
	l := strings.Split(strings.ReplaceAll(s, "\r", "\n"), "\n")
	for i := len(l) - 1; i >= 0; i-- {
		t := strings.TrimSpace(l[i])
		if m, ok := strings.CutPrefix(t, "ERROR:"); ok {
			return borner(strings.TrimSpace(m), 300)
		}
		if derniere == "" {
			derniere = t
		}
	}
	return borner(derniere, 300)
}

func borner(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// lignes decoupe un flux en lignes completes.
type lignes struct {
	fn    func(string)
	reste []byte
}

func (w *lignes) Write(p []byte) (int, error) {
	w.reste = append(w.reste, p...)
	for {
		i := bytes.IndexAny(w.reste, "\r\n")
		if i < 0 {
			break
		}
		if i > 0 {
			w.fn(string(w.reste[:i]))
		}
		w.reste = w.reste[i+1:]
	}
	return len(p), nil
}

// finTexte garde les max derniers octets ecrits.
type finTexte struct {
	max int
	b   []byte
}

func (w *finTexte) Write(p []byte) (int, error) {
	w.b = append(w.b, p...)
	if d := len(w.b) - w.max; d > 0 {
		w.b = append([]byte(nil), w.b[d:]...)
	}
	return len(p), nil
}

func (w *finTexte) String() string { return string(w.b) }
