package app

// Menage de la carte apres publication, fait par Merlinus (BUGS.md B2), et
// verification/reparation des medias que la boite a perdus.
//
// clean_sd.cmd (le menage du firmware 2.1.23, appele par l'app officielle) ne
// reconnait comme medias d'un noeud que `<uuid>.mp3` et `<uuid>.jpg` : il
// efface donc les `<uuid>.aac` que l'arbre reference pourtant (m4a remuxes),
// que la boite sait lire. Merlinus ne l'appelle plus et supprime lui-meme,
// apres l'adoption du nouvel arbre, les seuls medias des noeuds RETIRES : uuid
// present dans l'arbre relu sur la boite en debut de publication, absent de
// l'arbre publie. Rien d'autre n'est touche (fichiers systeme, noms qui ne sont
// pas `<uuid>.<ext>`, orphelins anterieurs).
//
// En contrepartie, la publication verifie les medias de l'arbre publie que la
// boite n'a plus (effaces par un clean_sd anterieur, de Merlinus avant B2 ou
// de l'app officielle) et les renvoie depuis leur source locale : voir
// mediasAVerifier. Comme clean_sd n'efface .mp3 et .jpg qu'en orphelins (noeud
// sorti de la playlist) mais les .aac meme references (B2), la verification est
// partagee en deux passes (cout : op31 fait hacher le fichier par la boite) :
//   - a chaque publication, les seuls .aac : leur perte ne change pas la
//     playlist, donc n'est pas detectable par ailleurs ;
//   - en passe complete, .mp3 et .jpg : declenchee une premiere fois par boite
//     (marqueur absent), puis a chaque modification externe de la playlist
//     detectee (boiteModifieeExternement), seul cas ou des orphelins ont pu
//     etre effaces.

import (
	"encoding/json"
	"log"
	"regexp"
	"sort"
	"strings"

	"github.com/louis49/merlinus/internal/device"
	"github.com/louis49/merlinus/internal/library"
	"github.com/louis49/merlinus/internal/playlist"
	"github.com/louis49/merlinus/internal/store"
)

// extMenage : seules extensions supprimees par le menage (medias d'un noeud).
var extMenage = []string{"mp3", "aac", "jpg"}

var reUUIDStrict = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

const uuidNul = "00000000-0000-0000-0000-000000000000"

// fichiersARetirer liste, triees, les medias a supprimer de la carte : pour
// chaque uuid de l'arbre d'avant absent de l'arbre d'apres, `<uuid>.mp3`,
// `<uuid>.aac` et `<uuid>.jpg`. Un uuid encore reference ailleurs (deplace, en
// double dans "Derniers ajouts") est garde, casse ignoree ; un identifiant qui
// n'est pas un uuid canonique en minuscules (ou l'uuid nul de la racine) est
// ignore : dans le doute, on ne supprime pas.
func fichiersARetirer(avant, apres map[string]bool) []string {
	garde := map[string]bool{}
	for u := range apres {
		garde[strings.ToLower(u)] = true
	}
	var noms []string
	for u := range avant {
		if garde[u] || u == uuidNul || !reUUIDStrict.MatchString(u) {
			continue
		}
		for _, ext := range extMenage {
			noms = append(noms, u+"."+ext)
		}
	}
	sort.Strings(noms)
	return noms
}

// retirerMedias supprime noms de la carte (op15, absence verifiee par op31).
// Non bloquant : la publication est deja faite, un echec laisse un orphelin
// sur la carte. Renvoie les noms dont l'absence est confirmee.
func retirerMedias(c *device.Client, mac string, noms []string) map[string]bool {
	absents := map[string]bool{}
	echecs := 0
	for _, nom := range noms {
		if err := c.SupprimerFichierVerifie(nom); err != nil {
			echecs++
			log.Printf("publication %s : suppression de %s non faite (%v)", mac, nom, err)
			continue
		}
		absents[nom] = true
	}
	log.Printf("publication %s : menage, %d noeud(s) retire(s), %d fichier(s) verifies absents, %d echec(s)",
		mac, len(noms)/len(extMenage), len(absents), echecs)
	return absents
}

// mediaAVerifier : un fichier que l'arbre publie attend sur la boite, avec sa
// source locale de reparation.
type mediaAVerifier struct {
	nom      string // nom sur la boite, ex. <uuid>.jpg
	source   string // chemin local (bibliotheque ou cache d'affichage)
	uuid     string // noeud concerne (pour les messages)
	histoire bool   // audio d'une histoire (pour le libelle de progression)
}

// mediasAVerifier liste, tries par nom, les medias de l'arbre publie dont la
// presence sur la boite doit etre verifiee, avec leur source locale de
// reparation. Seuls les fichiers dont on a une source locale sont listes : les
// audios officiels, que Merlinus ne peut pas renvoyer, ne sont pas verifies
// (cela evite aussi des allers-retours inutiles). Les noeuds nouveaux (deja
// envoyes par cette publication) et les illustrations couvertes par un _img sont
// exclus ; un meme uuid reference plusieurs fois (ex. etagere "Derniers ajouts")
// n'est verifie qu'une seule fois.
//
// complet=false (passe legere, a chaque publication) : seuls les .aac des
// histoires, que clean_sd efface meme references (B2) sans changer la
// playlist : leur perte n'est donc detectable que la. complet=true (passe
// complete) : s'y ajoutent le .mp3 des histoires (source bibliotheque) et le
// <uuid>.jpg de chaque noeud (sourceJPG : bibliotheque puis cache d'affichage),
// perdus uniquement en orphelins, cas detecte par le diff de playlist.
// sourceJPG n'est appelee qu'en passe complete ; nil possible sinon.
func mediasAVerifier(publie []*playlist.Node, nouveaux []string, couverts map[string]bool, complet bool, sourceJPG func(uuid string) string) []mediaAVerifier {
	neufs := map[string]bool{}
	for _, u := range nouveaux {
		neufs[u] = true
	}
	var out []mediaAVerifier
	for u := range playlist.Histoires(publie) {
		if neufs[u] {
			continue
		}
		switch ext := library.ExtensionAudio(u); ext {
		case "aac":
			out = append(out, mediaAVerifier{nom: u + ".aac", source: library.CheminAudio(u, "aac"), uuid: u, histoire: true})
		case "mp3":
			if complet {
				out = append(out, mediaAVerifier{nom: u + ".mp3", source: library.CheminAudio(u, "mp3"), uuid: u, histoire: true})
			}
		}
	}
	if complet && sourceJPG != nil {
		for u := range playlist.UUIDs(publie) {
			if neufs[u] || couverts[u] {
				continue
			}
			src := sourceJPG(u)
			if src == "" {
				continue // pas de source locale : non reparable, on ne verifie pas
			}
			out = append(out, mediaAVerifier{nom: u + ".jpg", source: src, uuid: u})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].nom < out[j].nom })
	return out
}

// ficVerificationMedias : marqueur qu'une passe complete de verification des
// medias a ete menee sans coupure pour cette boite, suivie d'une publication
// reussie. Vit avec le cache de la boite : perdu avec lui (retrait, purge), il
// sera reecrit a la prochaine publication.
func ficVerificationMedias(mac string) string { return dirCacheBoite(mac) + "/verification-medias" }

// verificationMediasFaite indique qu'une passe complete a deja abouti pour
// cette boite.
func verificationMediasFaite(mac string) bool { return store.Has(ficVerificationMedias(mac)) }

// boiteModifieeExternement indique que la playlist relue sur la boite differe
// de l'arbre en cache par ses uuid : quelque chose a ecrit sur la boite sans
// passer par Merlinus (typiquement une synchro de l'app officielle, qui
// repousse sa playlist puis passe clean_sd). Cache absent ou illisible : on
// declare le changement : direction sure, une passe de verification ne fait que
// renvoyer des fichiers manquants, jamais n'en supprime.
func boiteModifieeExternement(mac string, reel []*playlist.Node) bool {
	data, err := store.Load(ficArbre(mac))
	if err != nil {
		return true
	}
	var cache []*playlist.Node
	if json.Unmarshal(data, &cache) != nil {
		return true
	}
	return !memesUUIDs(reel, cache)
}

// memesUUIDs : meme ensemble d'uuid (titres, ordre et dates ignores ; les
// references dupliquees de l'etagere "Derniers ajouts" se collapsent dans
// l'ensemble).
func memesUUIDs(a, b []*playlist.Node) bool {
	ua, ub := playlist.UUIDs(a), playlist.UUIDs(b)
	if len(ua) != len(ub) {
		return false
	}
	for u := range ua {
		if !ub[u] {
			return false
		}
	}
	return true
}
