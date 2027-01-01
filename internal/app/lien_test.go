package app

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image/jpeg"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/louis49/merlinus/internal/library"
	"github.com/louis49/merlinus/internal/store"
)

// Le binaire de test se fait passer pour yt-dlp quand cette variable est posee.
const envFauxYtDlp = "MERLINUS_APP_FAUX_YTDLP"

// webpRouge : vignette WebP 32x18 (16:9), entierement rouge.
const webpRouge = "UklGRkwAAABXRUJQVlA4IEAAAABQAwCdASogABIAPpFCnEolo6KhqAgAsBIJZQDGqoAAQFEcAAD+7tPf/uOwN14t//ucD/ucD/ucD+NspCdnCgAA"

// fauxYtDlp : https://exemple.test/<id>. "liste" est une playlist (a, sansimage,
// echec, b) ; "echec" echoue ; "lent" attend. L'audio finit par "egalise" si
// l'egalisation du volume est demandee.
func fauxYtDlp(args []string) int {
	lien := args[len(args)-1]
	id := lien[strings.LastIndexByte(lien, '/')+1:]
	if slices.Contains(args, "--dump-single-json") {
		if id != "liste" {
			fmt.Printf(`{"_type":"video","extractor_key":"Test","id":%q,"title":"Titre %s","duration":60}`, id, id)
			return 0
		}
		var l []string
		for _, e := range []string{"a", "sansimage", "echec", "b"} {
			l = append(l, fmt.Sprintf(`{"_type":"url","ie_key":"Test","id":%q,"url":"https://exemple.test/%s","title":"Titre %s"}`, e, e, e))
		}
		fmt.Printf(`{"_type":"playlist","title":"Contes","playlist_count":4,"entries":[%s]}`, strings.Join(l, ","))
		return 0
	}
	dossier := args[slices.Index(args, "--paths")+1]
	switch id {
	case "echec":
		fmt.Fprintln(os.Stderr, "ERROR: video indisponible")
		return 1
	case "lent":
		time.Sleep(time.Minute)
	}
	audio := bytes.Repeat([]byte(id), 4096)
	if slices.Contains(args, "--postprocessor-args") {
		audio = append(audio, "egalise"...)
	}
	os.WriteFile(filepath.Join(dossier, "audio.mp3"), audio, 0o600)
	if id != "sansimage" {
		img, _ := base64.StdEncoding.DecodeString(webpRouge)
		os.WriteFile(filepath.Join(dossier, "audio.webp"), img, 0o600)
	}
	return 0
}

// appLien : application dont les outils sont le binaire de test, registre vide.
func appLien(t *testing.T) *App {
	t.Helper()
	t.Setenv(envFauxYtDlp, "1")
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("TMP", os.Getenv("TMPDIR"))
	a := NewApp()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{outilYtDlp, outilFFmpeg} {
		if err := a.enregistrerOutil(n, exe); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, h := range a.lirePerso() {
			_ = library.SupprimerMedia(h.UUID)
		}
		_ = store.Remove(ficPerso)
		_ = store.Remove(ficOutils)
	})
	return a
}

func uuids(l []LienVideo) []string {
	var out []string
	for _, v := range l {
		out = append(out, v.UUID)
	}
	return out
}

func TestImportPlaylist(t *testing.T) {
	a := appLien(t)
	r, err := a.AnalyserLien("https://exemple.test/liste")
	if err != nil || !r.Playlist || r.Titre != "Contes" || len(r.Videos) != 4 || r.Videos[0].Deja {
		t.Fatalf("%+v, %v", r, err)
	}
	b, err := a.ImporterLiens(uuids(r.Videos), true)
	if err != nil || b.Importes != 3 || b.Annule || len(b.Echecs) != 1 {
		t.Fatalf("%+v, %v", b, err)
	}
	if e := b.Echecs[0]; e.Titre != "Titre echec" || !strings.Contains(e.Erreur, "err_lien_echec") || !strings.Contains(e.Erreur, "video indisponible") {
		t.Errorf("echec : %+v", e)
	}
	l := a.lirePerso()
	if len(l) != 3 || l[0].Titre != "Titre a" || l[0].Ext != "mp3" || !l[0].Cover || l[1].Cover || !l[2].Cover {
		t.Fatalf("registre : %+v", l)
	}
	// Vignette 16:9 : rendue entiere en JPEG 128x128, format impose par la boite.
	img, err := jpeg.Decode(bytes.NewReader(library.IllustrationJPEG(l[0].UUID)))
	if err != nil || img.Bounds().Dx() != 128 || img.Bounds().Dy() != 128 {
		t.Fatalf("illustration : %v", err)
	}
	if r, g, _, _ := img.At(64, 64).RGBA(); r>>8 < 200 || g>>8 > 60 {
		t.Errorf("couleur de la vignette : r=%d g=%d", r>>8, g>>8)
	}
	if reste, _ := filepath.Glob(filepath.Join(os.TempDir(), "merlinus-lien-*")); len(reste) != 0 {
		t.Errorf("dossiers temporaires restants : %v", reste)
	}
	// Le menage de demarrage garde les histoires importees.
	if n, _, err := purgerBibliotheque(); err != nil || library.ExtensionAudio(l[0].UUID) != "mp3" {
		t.Errorf("menage : %d supprime(s), %v", n, err)
	}
}

// Reimporter le meme lien ne cree pas de doublon et respecte le titre et
// l'image choisis par l'utilisateur.
func TestReimportLien(t *testing.T) {
	a := appLien(t)
	importer := func() string {
		r, err := a.AnalyserLien("https://exemple.test/a")
		if err != nil || len(r.Videos) != 1 {
			t.Fatalf("%+v, %v", r, err)
		}
		if b, err := a.ImporterLiens(uuids(r.Videos), true); err != nil || b.Importes != 1 {
			t.Fatalf("%+v, %v", b, err)
		}
		return r.Videos[0].UUID
	}
	u := importer()
	a.RenommerHistoirePerso(u, "Mon titre")
	if err := store.Save(library.CheminIllustration(u), []byte("mon image")); err != nil {
		t.Fatal(err)
	}
	if r, _ := a.AnalyserLien("https://exemple.test/a"); !r.Videos[0].Deja {
		t.Error("video deja importee non signalee")
	}
	if importer() != u {
		t.Error("uuid instable")
	}
	l := a.lirePerso()
	if len(l) != 1 || l[0].Titre != "Mon titre" || !l[0].Cover || string(library.IllustrationJPEG(u)) != "mon image" {
		t.Errorf("registre : %+v", l)
	}
}

// Le volume est egalise par defaut ; le choix contraire est retenu, et changer de
// programme ne l'efface pas.
func TestEgaliserVolume(t *testing.T) {
	a := appLien(t)
	if !a.OutilsLien().Egaliser {
		t.Error("volume non egalise par defaut")
	}
	for _, egaliser := range []bool{false, true} {
		if err := a.ReglerEgaliser(egaliser); err != nil {
			t.Fatal(err)
		}
		if err := a.enregistrerOutil(outilFFmpeg, a.lireOutils().YtDlp); err != nil {
			t.Fatal(err)
		}
		if e := a.OutilsLien(); e.Egaliser != egaliser || e.YtDlp.Chemin == "" {
			t.Errorf("choix %v non retenu : %+v", egaliser, e)
		}
		r, err := a.AnalyserLien("https://exemple.test/a")
		if err != nil {
			t.Fatal(err)
		}
		if b, err := a.ImporterLiens(uuids(r.Videos), egaliser); err != nil || b.Importes != 1 {
			t.Fatalf("%+v, %v", b, err)
		}
		audio, err := store.Load(library.CheminAudio(r.Videos[0].UUID, "mp3"))
		if err != nil || bytes.HasSuffix(audio, []byte("egalise")) != egaliser {
			t.Errorf("egaliser = %v : option mal transmise (%v)", egaliser, err)
		}
	}
}

func TestAnnulerImportLien(t *testing.T) {
	a := appLien(t)
	r, err := a.AnalyserLien("https://exemple.test/lent")
	if err != nil {
		t.Fatal(err)
	}
	fini := make(chan BilanLien, 1)
	go func() {
		b, _ := a.ImporterLiens(uuids(r.Videos), true)
		fini <- b
	}()
	for i := 0; ; i++ {
		if l, _ := filepath.Glob(filepath.Join(os.TempDir(), "merlinus-lien-*")); len(l) == 1 {
			break
		}
		if i > 500 {
			t.Fatal("import non demarre")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := a.AnalyserLien("https://exemple.test/a"); cleErreur(err) != "err_lien_occupe" {
		t.Errorf("deux operations a la fois : %v", err)
	}
	a.shutdown(nil)
	select {
	case b := <-fini:
		if !b.Annule || b.Importes != 0 {
			t.Errorf("%+v", b)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("annulation sans effet")
	}
	if l, _ := filepath.Glob(filepath.Join(os.TempDir(), "merlinus-lien-*")); len(l) != 0 {
		t.Errorf("dossier temporaire restant : %v", l)
	}
	if len(a.lirePerso()) != 0 {
		t.Error("histoire inscrite malgre l'annulation")
	}
	a.AnnulerImportLien() // sans operation : sans effet
}

func TestLienRefus(t *testing.T) {
	a := appLien(t)
	if _, err := a.AnalyserLien("--exec=calc"); cleErreur(err) != "err_lien_url" {
		t.Errorf("url : %v", err)
	}
	if _, err := a.ImporterLiens([]string{"inconnu"}, true); cleErreur(err) != "err_lien_perime" {
		t.Errorf("uuid inconnu : %v", err)
	}
	if _, err := a.ChoisirOutil("autre"); cleErreur(err) != "err_outil_introuvable" {
		t.Errorf("outil inconnu : %v", err)
	}
	if err := a.enregistrerOutil(outilYtDlp, filepath.Join(t.TempDir(), "absent.exe")); err != nil {
		t.Fatal(err)
	}
	if e := a.OutilsLien(); e.Pret || !strings.Contains(e.YtDlp.Erreur, "err_outil_introuvable") || !strings.Contains(e.FFmpeg.Erreur, "err_outil_pas_ffmpeg") {
		t.Errorf("%+v", e)
	}
	if _, err := a.AnalyserLien("https://exemple.test/a"); cleErreur(err) != "err_lien_outils" {
		t.Errorf("programme absent : %v", err)
	}
	_ = store.Remove(ficOutils)
	if _, err := a.AnalyserLien("https://exemple.test/a"); cleErreur(err) != "err_lien_outils" {
		t.Errorf("sans outils : %v", err)
	}
}
