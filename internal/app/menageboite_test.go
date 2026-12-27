package app

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/louis49/merlinus/internal/library"
	"github.com/louis49/merlinus/internal/playlist"
	"github.com/louis49/merlinus/internal/store"
)

func TestFichiersARetirer(t *testing.T) {
	const (
		garde   = "a0000000-0000-4000-8000-00000000000a"
		retire  = "a0000000-0000-4000-8000-00000000000b"
		deplace = "a0000000-0000-4000-8000-00000000000c"
	)
	avant := map[string]bool{garde: true, retire: true, deplace: true, uuidNul: true, "Cat": true, "A0000000-0000-4000-8000-00000000000D": true}
	apres := map[string]bool{garde: true, "A0000000-0000-4000-8000-00000000000C": true, "a0000000-0000-4000-8000-00000000000e": true} // deplace, en majuscules
	got := fichiersARetirer(avant, apres)
	want := []string{retire + ".aac", retire + ".jpg", retire + ".mp3"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("fichiersARetirer = %v, attendu %v", got, want)
	}
	if got := fichiersARetirer(map[string]bool{garde: true}, map[string]bool{garde: true}); len(got) != 0 {
		t.Errorf("rien de retire, obtenu %v", got)
	}
}

func TestMediasAVerifier(t *testing.T) {
	boiteVierge(t, "02:00:00:00:5c:05") // store isole
	const (
		hAAC   = "a0000000-0000-4000-8000-0000000000a1"
		hMP3   = "a0000000-0000-4000-8000-0000000000a2"
		hNeuf  = "a0000000-0000-4000-8000-0000000000a3"
		radio  = "a0000000-0000-4000-8000-0000000000a4"
		statio = "a0000000-0000-4000-8000-0000000000a5"
	)
	for rel, d := range map[string][]byte{
		library.CheminAudio(hAAC, "aac"):   {1},
		library.CheminAudio(hMP3, "mp3"):   {1},
		library.CheminAudio(hNeuf, "aac"):  {1},
		library.CheminAudio(statio, "aac"): {1}, // station webradio : pas une histoire
		library.CheminIllustration(hAAC):   {2},
	} {
		if err := store.Save(rel, d); err != nil {
			t.Fatal(err)
		}
	}
	arbre := []*playlist.Node{
		{UUID: pCat, Title: "Cat", Children: []*playlist.Node{{UUID: hAAC, Title: "A"}, {UUID: hMP3, Title: "M"}, {UUID: hNeuf, Title: "N"}}},
		{UUID: radio, Title: "Radio", Webradio: 1, Children: []*playlist.Node{{UUID: statio, Title: "S"}}},
		// Reference dupliquee (etagere "Derniers ajouts") : ne doit pas dupliquer le .jpg.
		{UUID: "a0000000-0000-4000-8000-0000000000d1", Title: "Derniers ajouts", Children: []*playlist.Node{{UUID: hAAC, Title: "A"}}},
	}
	noms := func(ms []mediaAVerifier) []string {
		var out []string
		for _, m := range ms {
			out = append(out, m.nom)
		}
		return out
	}
	// sourceJPG : la bibliotheque pour hAAC, une source quelconque pour la
	// station (logo), "" pour tout le reste (noeuds sans source locale).
	sourceJPG := func(u string) string {
		switch u {
		case hAAC:
			return library.CheminIllustration(u)
		case statio:
			return "cache/boites/x/affichage/" + u + ".jpg"
		}
		return ""
	}

	// Passe legere : seuls les .aac des histoires (B2), hors noeuds nouveaux.
	// hMP3 (mp3) et la station (pas une histoire) n'y sont pas ; hNeuf est exclu.
	got := mediasAVerifier(arbre, []string{hNeuf}, nil, false, sourceJPG)
	if !reflect.DeepEqual(noms(got), []string{hAAC + ".aac"}) {
		t.Errorf("passe legere = %v, attendu [%s.aac]", noms(got), hAAC)
	}
	if len(got) != 1 || !got[0].histoire || got[0].source != library.CheminAudio(hAAC, "aac") || got[0].uuid != hAAC {
		t.Errorf("entree .aac inattendue : %+v", got[0])
	}

	// Passe complete : .mp3 et .jpg s'ajoutent. La station a son logo verifie
	// (sourceJPG la fournit) ; les noeuds sans source locale (Cat, Radio, hMP3
	// pour son jpg) ne sont pas verifies.
	want := []string{hAAC + ".aac", hAAC + ".jpg", hMP3 + ".mp3", statio + ".jpg"}
	got = mediasAVerifier(arbre, []string{hNeuf}, nil, true, sourceJPG)
	if !reflect.DeepEqual(noms(got), want) {
		t.Errorf("passe complete = %v, attendu %v", noms(got), want)
	}
	for _, m := range got {
		if m.nom == statio+".jpg" && m.histoire {
			t.Errorf("logo de station marque comme histoire : %+v", m)
		}
	}

	// Illustration couverte par un _img (deja envoyee) : exclue de la passe.
	got = mediasAVerifier(arbre, []string{hNeuf}, map[string]bool{hAAC: true}, true, sourceJPG)
	if !reflect.DeepEqual(noms(got), []string{hAAC + ".aac", hMP3 + ".mp3", statio + ".jpg"}) {
		t.Errorf("passe complete avec couverts = %v", noms(got))
	}
}

func TestMemesUUIDs(t *testing.T) {
	a := []*playlist.Node{{UUID: pCat, Title: "Cat", Children: []*playlist.Node{{UUID: pH1, Title: "H1"}}}}
	// Titres differents, meme ensemble d'uuid.
	b := []*playlist.Node{{UUID: pCat, Title: "Cat renommee", Children: []*playlist.Node{{UUID: pH1, Title: "H1 bis"}}}}
	if !memesUUIDs(a, b) {
		t.Error("memes uuid, titres differents : faux negatif")
	}
	// Reference dupliquee (etagere "Derniers ajouts") : l'ensemble collapse.
	c := []*playlist.Node{a[0], {UUID: pH1, Title: "H1"}}
	if !memesUUIDs(a, c) {
		t.Error("reference dupliquee : faux negatif")
	}
	// UUID different, ou arbre vide.
	d := []*playlist.Node{{UUID: pCat, Title: "Cat", Children: []*playlist.Node{{UUID: pH2, Title: "H2"}}}}
	if memesUUIDs(a, d) {
		t.Error("uuid different : faux positif")
	}
	if memesUUIDs(a, nil) {
		t.Error("arbre vide : faux positif")
	}
}

func TestBoiteModifieeExternement(t *testing.T) {
	mac := boiteVierge(t, "02:00:00:00:5c:06")
	reel := arbreReel()
	// Cache absent : changement declare (direction sure).
	if !boiteModifieeExternement(mac, reel) {
		t.Error("cache absent : non detecte")
	}
	// Cache identique : pas de changement.
	d, err := json.Marshal(reel)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(ficArbre(mac), d); err != nil {
		t.Fatal(err)
	}
	if boiteModifieeExternement(mac, reel) {
		t.Error("cache identique : faux positif")
	}
	// Un noeud de plus dans la playlist relue : changement detecte.
	autre := append([]*playlist.Node{}, reel...)
	autre = append(autre, &playlist.Node{UUID: pH3, Title: "H3"})
	if !boiteModifieeExternement(mac, autre) {
		t.Error("noeud en plus : non detecte")
	}
	// Cache illisible : changement declare.
	if err := store.Save(ficArbre(mac), []byte("{pas du json")); err != nil {
		t.Fatal(err)
	}
	if !boiteModifieeExternement(mac, reel) {
		t.Error("cache illisible : non declare")
	}
}
