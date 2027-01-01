package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Le binaire de test se fait passer pour yt-dlp quand cette variable est posee.
const envFaux = "MERLINUS_FAUX_YTDLP"

func TestMain(m *testing.M) {
	if mode := os.Getenv(envFaux); mode != "" {
		os.Exit(fauxYtDlp(mode, os.Args[1:]))
	}
	os.Exit(m.Run())
}

func fauxYtDlp(mode string, args []string) int {
	dossier := ""
	if i := slices.Index(args, "--paths"); i >= 0 {
		dossier = args[i+1]
	}
	ecrire := func(nom, contenu string) { _ = os.WriteFile(filepath.Join(dossier, nom), []byte(contenu), 0o600) }
	switch mode {
	case "version":
		fmt.Println("2026.12.12")
	case "autre":
		fmt.Println("bonjour")
	case "succes":
		fmt.Println("[youtube] abc: Downloading webpage")
		fmt.Println(prefixeProgre + " 50 100 NA")
		fmt.Println(prefixeProgre + " 100 100 NA")
		fmt.Println("[ExtractAudio] Destination: audio.mp3")
		ecrire("audio.mp3", "son")
		ecrire("audio.webp", "image")
		ecrire("audio.info.json", `{"title":" L'Ours \ud83e\uddf8 "}`)
	case "rien":
	case "echec":
		fmt.Fprintln(os.Stderr, "WARNING: rien de grave")
		fmt.Fprintln(os.Stderr, "ERROR: [youtube] abc: This video is unavailable")
		return 1
	case "refus": // 403 ; compte les essais, et reussit au rang demande
		compteur := os.Getenv("MERLINUS_FAUX_COMPTEUR")
		avant, _ := os.ReadFile(compteur)
		_ = os.WriteFile(compteur, append(avant, 'x'), 0o600)
		if fmt.Sprint(len(avant)+1) == os.Getenv("MERLINUS_FAUX_RANG") && !existe(filepath.Join(dossier, "audio.webm.part")) {
			ecrire("audio.mp3", "son")
			return 0
		}
		ecrire("audio.webm.part", "partiel")
		fmt.Fprintln(os.Stderr, "ERROR: unable to download video data: HTTP Error 403: Forbidden")
		return 1
	case "long": // lance un descendant qui bat, puis attend
		c := exec.Command(os.Args[0], args...)
		c.Env = append(os.Environ(), envFaux+"=battement")
		if c.Start() != nil {
			return 1
		}
		time.Sleep(time.Minute)
	case "battement":
		_ = os.WriteFile(filepath.Join(os.TempDir(), "extrait"), []byte("x"), 0o600)
		ecrire("tmp", os.TempDir())
		for i := 0; i < 1200; i++ {
			ecrire("battement", fmt.Sprint(i))
			time.Sleep(50 * time.Millisecond)
		}
	}
	return 0
}

func existeDossier(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func faux(t *testing.T, mode string) Outils {
	t.Helper()
	t.Setenv(envFaux, mode)
	return Outils{YtDlp: os.Args[0], FFmpeg: filepath.Join("outils", "ffmpeg")}
}

func TestVersions(t *testing.T) {
	if v, err := VersionYtDlp(context.Background(), faux(t, "version").YtDlp); err != nil || v != "2026.12.12" {
		t.Errorf("version = %q, %v", v, err)
	}
	if _, err := VersionYtDlp(context.Background(), faux(t, "autre").YtDlp); !errors.Is(err, ErrPasYtDlp) {
		t.Errorf("autre programme : %v", err)
	}
	if _, err := VersionFFmpeg(context.Background(), os.Args[0]); !errors.Is(err, ErrPasFFmpeg) {
		t.Errorf("nom inattendu : %v", err)
	}
	if v, ok := versionFFmpeg("ffmpeg version n9.1-69 Copyright (c)\nbuilt"); !ok || v != "n9.1-69" {
		t.Errorf("versionFFmpeg = %q %v", v, ok)
	}
	for v, want := range map[string]bool{"v24.3.0\n": true, "v22.0.0": true, "v20.9.0": false, "": false} {
		if nodeSuffisant(v) != want {
			t.Errorf("nodeSuffisant(%q) != %v", v, want)
		}
	}
}

func TestNormaliserURL(t *testing.T) {
	bons := map[string]string{
		` "https://www.youtube.com/watch?v=a&list=b" `: "https://www.youtube.com/watch?v=a&list=b",
		"youtu.be/abc":              "https://youtu.be/abc",
		"www.youtube.com/watch?v=a": "https://www.youtube.com/watch?v=a",
		"HTTP://exemple.fr/x":       "HTTP://exemple.fr/x",
	}
	for in, want := range bons {
		if got, err := NormaliserURL(in); err != nil || got != want {
			t.Errorf("%q -> %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "bonjour", "--exec=calc", "-J", "file:///etc/passwd", "ftp://a/b", "https://", "https://a/b c", "javascript:alert(1)"} {
		if got, err := NormaliserURL(in); !errors.Is(err, ErrURL) {
			t.Errorf("%q accepte : %q", in, got)
		}
	}
}

func TestEstYouTube(t *testing.T) {
	for u, want := range map[string]bool{
		"https://youtu.be/a": true, "https://music.youtube.com/watch?v=a": true,
		"https://youtube.com.exemple.fr/a": false, "https://exemple.fr/youtube.com": false,
	} {
		if EstYouTube(u) != want {
			t.Errorf("EstYouTube(%q) != %v", u, want)
		}
	}
}

// L'URL est toujours le dernier argument, juste apres "--".
func TestArguments(t *testing.T) {
	o := Outils{YtDlp: "yt-dlp", FFmpeg: filepath.Join("mes outils", "ffmpeg.exe")}
	for _, args := range [][]string{argsAnalyse("https://a/b"), argsTelechargement(o, "https://a/b", "d", true), argsTelechargement(o, "https://a/b", "d", false)} {
		if n := len(args); args[n-1] != "https://a/b" || args[n-2] != "--" || args[0] != "--ignore-config" {
			t.Errorf("arguments : %q", args)
		}
	}
	args := argsTelechargement(o, "https://a/b", "d", true)
	if i := slices.Index(args, "--ffmpeg-location"); args[i+1] != "mes outils" {
		t.Errorf("dossier de ffmpeg : %q", args[i+1])
	}
	// Volume : encodeur impose, sinon echec sur une video dont l'audio est deja en MP3.
	if i := slices.Index(args, "--postprocessor-args"); !strings.HasPrefix(args[i+1], "ExtractAudio+ffmpeg_o:-c:a libmp3lame -af loudnorm=") {
		t.Errorf("volume : %q", args[i+1])
	}
	if args := argsTelechargement(o, "https://a/b", "d", false); slices.Contains(args, "--postprocessor-args") {
		t.Errorf("volume d'origine : %q", args)
	}
}

func TestDecoderVideo(t *testing.T) {
	a, err := decoderAnalyse([]byte(`{"_type":"video","id":"abc","title":"L'Ours \ud83e\uddf8","extractor_key":"Youtube",
		"duration":495,"live_status":"not_live","availability":"public","url":"https://media.invalid/ephemere"}`), "https://youtu.be/abc")
	if err != nil || a.Playlist || len(a.Entrees) != 1 {
		t.Fatalf("%+v, %v", a, err)
	}
	if e := a.Entrees[0]; e != (Entree{Cle: "Youtube:abc", URL: "https://youtu.be/abc", Titre: "L'Ours 🧸", Duree: 495}) {
		t.Errorf("entree : %+v", e)
	}
	if _, err := decoderAnalyse([]byte(`{"id":"abc","title":"x","live_status":"is_live"}`), "https://youtu.be/abc"); !errors.Is(err, ErrVide) {
		t.Errorf("direct : %v", err)
	}
	if _, err := decoderAnalyse([]byte(`null pas du json`), "https://a/b"); err == nil {
		t.Error("JSON invalide accepte")
	}
}

func TestDecoderPlaylist(t *testing.T) {
	a, err := decoderAnalyse([]byte(`{"_type":"playlist","id":"PL","title":"Contes","playlist_count":250,"entries":[
		{"_type":"url","ie_key":"Youtube","id":"a","url":"https://www.youtube.com/watch?v=a","title":"Un","duration":53.6},
		{"_type":"url","ie_key":"Youtube","id":"p","url":"https://www.youtube.com/watch?v=p","title":"[Private video]","duration":null},
		{"_type":"url","ie_key":"Youtube","id":"l","url":"https://www.youtube.com/watch?v=l","title":"Direct","live_status":"is_live"},
		{"_type":"url","ie_key":"Youtube","id":"a","url":"https://www.youtube.com/watch?v=a","title":"Un"},
		{"_type":"url","ie_key":"YoutubeTab","id":"t","url":"https://www.youtube.com/playlist?list=t","title":"Sous-liste"},
		{"_type":"playlist","title":"Onglet","entries":[{"_type":"url","ie_key":"Youtube","id":"b","url":"https://www.youtube.com/watch?v=b","title":null}]},
		{"_type":"url","ie_key":"Youtube","id":"f","url":"file:///x","title":"Mauvais lien"}
	]}`), "https://www.youtube.com/playlist?list=PL")
	if err != nil {
		t.Fatal(err)
	}
	want := []Entree{
		{Cle: "Youtube:a", URL: "https://www.youtube.com/watch?v=a", Titre: "Un", Duree: 54},
		{Cle: "Youtube:b", URL: "https://www.youtube.com/watch?v=b", Titre: "b"},
	}
	if !a.Playlist || a.Total != 250 || a.Titre != "Contes" || !slices.Equal(a.Entrees, want) {
		t.Errorf("%+v", a)
	}
}

func TestLireProgres(t *testing.T) {
	cas := []struct {
		l   string
		pct int
		ok  bool
	}{
		{prefixeProgre + " 50 200 NA", 25, true},
		{prefixeProgre + " 50 NA 100.0", 50, true},
		{prefixeProgre + " 50 NA NA", -1, true},
		{prefixeProgre + " NA NA NA", -1, true},
		{prefixeProgre + " 300 200 NA", 100, true},
		{"[download] 100%", 0, false},
	}
	for _, c := range cas {
		if pct, ok := lireProgres(c.l); pct != c.pct || ok != c.ok {
			t.Errorf("%q -> %d %v", c.l, pct, ok)
		}
	}
}

func TestMessageErreur(t *testing.T) {
	if m := messageErreur("WARNING: a\r\nERROR: vrai motif\r\n  File \"x.py\"\r\n"); m != "vrai motif" {
		t.Errorf("%q", m)
	}
	if m := messageErreur("premiere\nd\xe9rni\xe8re\n\n"); m != "d?rni?re" {
		t.Errorf("%q", m)
	}
	if m := messageErreur(""); m != "" {
		t.Errorf("%q", m)
	}
}

func TestTelecharger(t *testing.T) {
	d := t.TempDir()
	var suivi []string
	r, err := Telecharger(context.Background(), faux(t, "succes"), "https://a/b", d, true, func(p string, pct int) {
		suivi = append(suivi, fmt.Sprint(p, pct))
	})
	if err != nil {
		t.Fatal(err)
	}
	if r != (Resultat{Audio: filepath.Join(d, "audio.mp3"), Image: filepath.Join(d, "audio.webp"), Titre: "L'Ours 🧸"}) {
		t.Errorf("%+v", r)
	}
	if got := strings.Join(suivi, " "); got != "telechargement50 telechargement100 conversion-1" {
		t.Errorf("progression : %s", got)
	}
	if _, err := Telecharger(context.Background(), faux(t, "rien"), "https://a/b", t.TempDir(), true, nil); !errors.Is(err, ErrSansAudio) {
		t.Errorf("sans fichier : %v", err)
	}
	if _, err := Telecharger(context.Background(), faux(t, "echec"), "https://a/b", t.TempDir(), true, nil); err == nil || err.Error() != "[youtube] abc: This video is unavailable" {
		t.Errorf("echec : %v", err)
	}
}

// Un 403 passager est reessaye (dossier vide entre deux essais), un nombre
// borne de fois.
func TestReessai403(t *testing.T) {
	defer func(d time.Duration) { pause403 = d }(pause403)
	pause403 = time.Millisecond
	for _, c := range []struct {
		rang   string
		essais int
		ok     bool
	}{{"3", 3, true}, {"jamais", essais403, false}} {
		compteur := filepath.Join(t.TempDir(), "essais")
		t.Setenv("MERLINUS_FAUX_COMPTEUR", compteur)
		t.Setenv("MERLINUS_FAUX_RANG", c.rang)
		_, err := Telecharger(context.Background(), faux(t, "refus"), "https://a/b", t.TempDir(), true, nil)
		n, _ := os.ReadFile(compteur)
		if (err == nil) != c.ok || len(n) != c.essais {
			t.Errorf("rang %s : %d essais, %v", c.rang, len(n), err)
		}
	}
}

// L'annulation arrete aussi les descendants : le fichier de battement, reecrit
// en boucle par le petit processus, ne change plus.
func TestAnnulationTueLesDescendants(t *testing.T) {
	d := t.TempDir()
	battement := filepath.Join(d, "battement")
	ctx, annuler := context.WithCancel(context.Background())
	defer annuler()
	fini := make(chan error, 1)
	o := faux(t, "long")
	go func() {
		_, err := Telecharger(ctx, o, "https://a/b", d, true, nil)
		fini <- err
	}()
	limite := time.Now().Add(20 * time.Second)
	for !existe(battement) {
		if time.Now().After(limite) {
			t.Fatal("le descendant n'a pas demarre")
		}
		time.Sleep(20 * time.Millisecond)
	}
	annuler()
	select {
	case err := <-fini:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("erreur = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("annulation sans effet")
	}
	time.Sleep(200 * time.Millisecond)
	avant, _ := os.ReadFile(battement)
	time.Sleep(500 * time.Millisecond)
	apres, _ := os.ReadFile(battement)
	if string(avant) != string(apres) {
		t.Error("le descendant tourne encore apres l'annulation")
	}
	// Le dossier temporaire du programme arrete est efface avec lui.
	tmp, err := os.ReadFile(filepath.Join(d, "tmp"))
	if err != nil || filepath.Clean(string(tmp)) == filepath.Clean(os.TempDir()) || existeDossier(string(tmp)) {
		t.Errorf("dossier temporaire %q : %v", tmp, err)
	}
}
