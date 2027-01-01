package app

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/louis49/merlinus/internal/itunes"
	"github.com/louis49/merlinus/internal/library"
	"github.com/louis49/merlinus/internal/store"
	"github.com/louis49/merlinus/internal/ytdlp"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// Import d'histoires depuis un lien ("Mes histoires") : yt-dlp et ffmpeg,
// installes par l'utilisateur, fournissent un MP3 et une vignette ; le resultat
// est une histoire perso comme une autre (perso.go).

const ficOutils = "travail/outils.json"

// Outils que l'IHM demande a l'utilisateur de designer.
const (
	outilYtDlp  = "ytdlp"
	outilFFmpeg = "ffmpeg"
)

// reglagesLien : contenu de outils.json. VolumeOrigine : ne pas egaliser le
// volume ; absent par defaut, donc volume egalise.
type reglagesLien struct {
	YtDlp         string `json:"ytdlp,omitempty"`
	FFmpeg        string `json:"ffmpeg,omitempty"`
	VolumeOrigine bool   `json:"volume_origine,omitempty"`
}

// Outil : etat d'un programme externe, pour l'IHM.
type Outil struct {
	Nom     string `json:"nom"`
	Chemin  string `json:"chemin,omitempty"`
	Version string `json:"version,omitempty"` // non vide : programme utilisable
	Erreur  string `json:"erreur,omitempty"`  // format ErreurIHM ; vide si non renseigne
}

// EtatOutils : programmes requis, et presence d'un moteur JavaScript (conseille
// pour YouTube, jamais bloquant). Egaliser : dernier choix de l'utilisateur pour
// le volume.
type EtatOutils struct {
	YtDlp    Outil `json:"ytdlp"`
	FFmpeg   Outil `json:"ffmpeg"`
	MoteurJS bool  `json:"moteur_js"`
	Pret     bool  `json:"pret"`
	Egaliser bool  `json:"egaliser"`
}

// LienVideo : une video proposee a l'import.
type LienVideo struct {
	UUID  string `json:"uuid"`
	Titre string `json:"titre"`
	Duree int    `json:"duree"` // secondes, 0 si inconnue
	Deja  bool   `json:"deja"`  // deja dans "Mes histoires"
}

// LienAnalyse : contenu d'un lien.
type LienAnalyse struct {
	Titre    string      `json:"titre"`
	Playlist bool        `json:"playlist"`
	Total    int         `json:"total"` // annonce par la playlist, videos indisponibles comprises
	Videos   []LienVideo `json:"videos"`
}

// ProgresLien : evenement "lien:progres".
type ProgresLien struct {
	N     int    `json:"n"` // rang de la video en cours, a partir de 1
	Total int    `json:"total"`
	Titre string `json:"titre"`
	Phase string `json:"phase"` // ytdlp.Phase*
	Pct   int    `json:"pct"`   // -1 si inconnu
}

// EchecLien : video non importee.
type EchecLien struct {
	Titre  string `json:"titre"`
	Erreur string `json:"erreur"` // format ErreurIHM
}

// BilanLien : resultat d'un import par lien.
type BilanLien struct {
	Importes int         `json:"importes"`
	Echecs   []EchecLien `json:"echecs"`
	Annule   bool        `json:"annule"`
}

// importLien : operation en cours (analyse ou import, une seule a la fois) et
// videos de la derniere analyse. L'IHM ne renvoie que des uuid : les adresses
// restent cote Go.
type importLien struct {
	mu      sync.Mutex
	annuler context.CancelFunc // nil si aucune operation
	fini    chan struct{}
	videos  map[string]ytdlp.Entree
}

// debuter reserve l'operation ; fin la libere.
func (i *importLien) debuter(parent context.Context) (ctx context.Context, fin func(), err error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.annuler != nil {
		return nil, nil, errIHM("err_lien_occupe")
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, annuler := context.WithCancel(parent)
	fini := make(chan struct{})
	i.annuler, i.fini = annuler, fini
	return ctx, func() {
		annuler()
		i.mu.Lock()
		i.annuler = nil
		i.mu.Unlock()
		close(fini)
	}, nil
}

// arreter demande l'arret de l'operation en cours ; le canal rendu se ferme
// quand elle est terminee (nil si aucune).
func (i *importLien) arreter() <-chan struct{} {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.annuler == nil {
		return nil
	}
	i.annuler()
	return i.fini
}

// shutdown : fermeture de l'application. Arrete yt-dlp et ffmpeg, et laisse le
// temps d'effacer le dossier temporaire.
func (a *App) shutdown(context.Context) {
	if fini := a.lien.arreter(); fini != nil {
		select {
		case <-fini:
		case <-time.After(5 * time.Second):
		}
	}
}

// ---- outils ----

func (a *App) lireOutils() reglagesLien {
	var c reglagesLien
	if d, err := store.Load(ficOutils); err == nil {
		_ = json.Unmarshal(d, &c)
	}
	return c
}

func (a *App) contexte() context.Context {
	if a.ctx == nil {
		return context.Background()
	}
	return a.ctx
}

// OutilsLien verifie les programmes enregistres (chacun est lance pour lire sa
// version).
func (a *App) OutilsLien() EtatOutils {
	c := a.lireOutils()
	e := EtatOutils{Egaliser: !c.VolumeOrigine}
	var wg sync.WaitGroup
	wg.Go(func() { e.YtDlp = a.verifierOutil(outilYtDlp, c.YtDlp) })
	wg.Go(func() { e.FFmpeg = a.verifierOutil(outilFFmpeg, c.FFmpeg) })
	wg.Go(func() { e.MoteurJS = ytdlp.MoteurJS(a.contexte()) })
	wg.Wait()
	e.Pret = e.YtDlp.Version != "" && e.FFmpeg.Version != ""
	return e
}

func (a *App) verifierOutil(nom, chemin string) Outil {
	o := Outil{Nom: nom, Chemin: chemin}
	if chemin == "" {
		return o
	}
	version := ytdlp.VersionYtDlp
	if nom == outilFFmpeg {
		version = ytdlp.VersionFFmpeg
	}
	v, err := version(a.contexte(), chemin)
	if err != nil {
		o.Erreur = erreurOutil(err).Error()
		return o
	}
	o.Version = v
	return o
}

// programmeAbsent : le chemin enregistre ne mene plus a un programme.
func programmeAbsent(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound)
}

func erreurOutil(err error) error {
	switch {
	case programmeAbsent(err):
		return errIHM("err_outil_introuvable")
	case errors.Is(err, ytdlp.ErrPasYtDlp):
		return errIHM("err_outil_pas_ytdlp")
	case errors.Is(err, ytdlp.ErrPasFFmpeg):
		return errIHM("err_outil_pas_ffmpeg")
	case errors.Is(err, ytdlp.ErrSansFFprobe):
		return errIHM("err_outil_ffprobe")
	}
	return errDetail("err_outil_lancement", err)
}

// ChoisirOutil ouvre le selecteur de fichiers natif pour designer yt-dlp ou
// ffmpeg, verifie le programme choisi et ne l'enregistre que s'il convient. Le
// chemin ne vient jamais du front : il designe un programme a executer. Renvoie
// l'etat de l'outil ; Chemin vide si l'utilisateur annule.
func (a *App) ChoisirOutil(nom string) (Outil, error) {
	if nom != outilYtDlp && nom != outilFFmpeg {
		return Outil{}, errIHM("err_outil_introuvable")
	}
	titre := "yt-dlp"
	if nom == outilFFmpeg {
		titre = "ffmpeg"
	}
	opts := wailsruntime.OpenDialogOptions{Title: titre}
	if runtime.GOOS == "windows" {
		opts.Filters = []wailsruntime.FileFilter{{DisplayName: titre + " (*.exe)", Pattern: "*.exe"}}
	}
	chemin, err := wailsruntime.OpenFileDialog(a.ctx, opts)
	if err != nil || chemin == "" {
		return Outil{Nom: nom}, err
	}
	o := a.verifierOutil(nom, chemin)
	if o.Version == "" {
		return o, nil
	}
	return o, a.enregistrerOutil(nom, chemin)
}

func (a *App) enregistrerOutil(nom, chemin string) error {
	return a.modifierOutils(func(c *reglagesLien) {
		if nom == outilFFmpeg {
			c.FFmpeg = chemin
		} else {
			c.YtDlp = chemin
		}
	})
}

// ReglerEgaliser retient, pour les prochains imports, s'il faut egaliser le
// volume.
func (a *App) ReglerEgaliser(egaliser bool) error {
	return a.modifierOutils(func(c *reglagesLien) { c.VolumeOrigine = !egaliser })
}

func (a *App) modifierOutils(f func(*reglagesLien)) error {
	a.muOutils.Lock()
	defer a.muOutils.Unlock()
	c := a.lireOutils()
	f(&c)
	d, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return store.Save(ficOutils, d)
}

// outilsPrets renvoie les chemins enregistres, ou une erreur s'il en manque un.
func (a *App) outilsPrets() (ytdlp.Outils, error) {
	c := a.lireOutils()
	if c.YtDlp == "" || c.FFmpeg == "" {
		return ytdlp.Outils{}, errIHM("err_lien_outils")
	}
	return ytdlp.Outils{YtDlp: c.YtDlp, FFmpeg: c.FFmpeg}, nil
}

// ---- analyse et import ----

// uuidLien : identite stable d'une video ; reimporter le meme lien met a jour la
// meme histoire.
func uuidLien(cle string) string { return itunes.UUIDDeterministe("ytdlp:" + cle) }

// erreurLien traduit un echec de yt-dlp. Sur YouTube sans moteur JavaScript, le
// message suggere d'en installer un.
func (a *App) erreurLien(lien string, err error) error {
	switch {
	case programmeAbsent(err):
		return errIHM("err_lien_outils")
	case errors.Is(err, context.DeadlineExceeded):
		return errIHM("err_lien_delai")
	case errors.Is(err, ytdlp.ErrVide):
		return errIHM("err_lien_vide")
	case errors.Is(err, ytdlp.ErrSansAudio):
		return errIHM("err_lien_sans_audio")
	case ytdlp.EstYouTube(lien) && !ytdlp.MoteurJS(a.contexte()):
		return errDetail("err_lien_echec_js", err)
	}
	return errDetail("err_lien_echec", err)
}

// AnalyserLien liste les videos derriere un lien, sans rien telecharger.
func (a *App) AnalyserLien(lien string) (LienAnalyse, error) {
	lien, err := ytdlp.NormaliserURL(lien)
	if err != nil {
		return LienAnalyse{}, errIHM("err_lien_url")
	}
	o, err := a.outilsPrets()
	if err != nil {
		return LienAnalyse{}, err
	}
	ctx, fin, err := a.lien.debuter(a.ctx)
	if err != nil {
		return LienAnalyse{}, err
	}
	defer fin()
	r, err := ytdlp.Analyser(ctx, o, lien)
	if errors.Is(err, context.Canceled) {
		return LienAnalyse{}, errIHM("err_lien_annule")
	}
	if err != nil {
		log.Printf("import par lien : analyse impossible (%v)", err)
		return LienAnalyse{}, a.erreurLien(lien, err)
	}
	deja := map[string]bool{}
	for _, h := range a.lirePerso() {
		deja[h.UUID] = true
	}
	out := LienAnalyse{Titre: r.Titre, Playlist: r.Playlist, Total: r.Total, Videos: []LienVideo{}}
	videos := map[string]ytdlp.Entree{}
	for _, e := range r.Entrees {
		u := uuidLien(e.Cle)
		videos[u] = e
		out.Videos = append(out.Videos, LienVideo{UUID: u, Titre: e.Titre, Duree: e.Duree, Deja: deja[u]})
	}
	a.lien.mu.Lock()
	a.lien.videos = videos
	a.lien.mu.Unlock()
	return out, nil
}

// ImporterLiens telecharge une a une les videos choisies (uuid de la derniere
// analyse), en egalisant ou non leur volume. Un echec n'arrete pas les suivantes ;
// l'annulation garde ce qui est deja importe.
func (a *App) ImporterLiens(uuids []string, egaliser bool) (BilanLien, error) {
	bilan := BilanLien{Echecs: []EchecLien{}}
	o, err := a.outilsPrets()
	if err != nil {
		return bilan, err
	}
	ctx, fin, err := a.lien.debuter(a.ctx)
	if err != nil {
		return bilan, err
	}
	defer fin()
	a.lien.mu.Lock()
	videos := a.lien.videos
	a.lien.mu.Unlock()
	for i, u := range uuids {
		e, ok := videos[u]
		if !ok {
			return bilan, errIHM("err_lien_perime")
		}
		p := ProgresLien{N: i + 1, Total: len(uuids), Titre: e.Titre, Phase: ytdlp.PhaseTelechargement}
		a.emit("lien:progres", p)
		err := a.importerVideo(ctx, o, u, e, egaliser, func(phase string, pct int) {
			if phase != p.Phase || pct != p.Pct {
				p.Phase, p.Pct = phase, pct
				a.emit("lien:progres", p)
			}
		})
		if ctx.Err() != nil {
			bilan.Annule = true
			return bilan, nil
		}
		if err != nil {
			log.Printf("import par lien : %s non importe (%v)", e.Cle, err)
			bilan.Echecs = append(bilan.Echecs, EchecLien{Titre: e.Titre, Erreur: a.erreurLien(e.URL, err).Error()})
			continue
		}
		bilan.Importes++
	}
	return bilan, nil
}

// AnnulerImportLien arrete l'analyse ou l'import en cours. Sans effet sinon.
func (a *App) AnnulerImportLien() { a.lien.arreter() }

// importerVideo telecharge une video dans un dossier temporaire puis la range
// dans "Mes histoires". Une histoire deja presente garde son titre et son
// illustration (l'utilisateur a pu les changer).
func (a *App) importerVideo(ctx context.Context, o ytdlp.Outils, uuid string, e ytdlp.Entree, egaliser bool, progres func(string, int)) error {
	tmp, err := os.MkdirTemp("", "merlinus-lien-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	r, err := ytdlp.Telecharger(ctx, o, e.URL, tmp, egaliser, progres)
	if err != nil {
		return err
	}
	audio, err := os.ReadFile(r.Audio)
	if err != nil {
		return err
	}
	illustree := store.Has(library.CheminIllustration(uuid))
	var image []byte
	if r.Image != "" && !illustree {
		image, _ = os.ReadFile(r.Image) // sans vignette, l'IHM genere un pictogramme
	}
	titre := r.Titre
	if titre == "" {
		titre = e.Titre
	}
	imp, err := library.ImporterAudio(uuid, r.Audio, audio, titre, image)
	if err != nil {
		return err
	}
	imp.CoverPresente = imp.CoverPresente || illustree
	a.inscrirePerso(imp, true)
	return nil
}
