// Import d'histoires depuis un lien ("Mes histoires") : fenetre qui designe
// yt-dlp et ffmpeg, liste les videos du lien et suit leur telechargement. Tout
// le travail est fait par le Go (internal/app/lien.go) ; la fenetre ne lui
// renvoie que des identifiants, jamais de chemin de programme.
import { OutilsLien, ChoisirOutil, AnalyserLien, ImporterLiens, AnnulerImportLien, ReglerEgaliser } from '../wailsjs/go/app/App';
import { EventsOn, ClipboardGetText } from '../wailsjs/runtime/runtime';
import { t, plur } from './i18n.js';
import { esc, escAttr, icone, msgErreur } from './composants.js';
import { fmtTemps } from './lecteur.js';

const OUTILS = [['ytdlp', 'yt-dlp'], ['ffmpeg', 'ffmpeg']];

// Lien plausible dans le presse-papiers (le Go fait la vraie verification).
const reLien = /^(https?:\/\/|(?:www\.|m\.|music\.)?(?:youtube\.com|youtu\.be)\/)\S+$/i;

// Lien YouTube vers une seule video, reconnu sans interroger le site. Dans le
// doute (playlist, chaine, autre site) : faux.
function estVideoSeule(lien) {
  let u;
  try { u = new URL(/^https?:/i.test(lien) ? lien : 'https://' + lien); } catch (_) { return false; }
  if (u.searchParams.has('list')) return false;
  const hote = u.hostname.replace(/^(www|m|music)\./, '');
  if (hote === 'youtu.be') return /^\/[\w-]{11}\/?$/.test(u.pathname);
  if (hote !== 'youtube.com') return false;
  return /^\/shorts\/[\w-]{11}\/?$/.test(u.pathname)
    || (u.pathname === '/watch' && /^[\w-]{11}$/.test(u.searchParams.get('v') || ''));
}

// Texte du presse-papiers sans espaces ni guillemets autour ; '' si ce n'est pas
// un lien.
function lienDe(texte) {
  const p = (texte || '').trim().replace(/^"|"$/g, '');
  return reLien.test(p) ? p : '';
}

// Meme lien, au protocole et au "www." pres.
const memeLien = (a, b) => [a, b].map((l) => l.trim().replace(/^https?:\/\//i, '').replace(/^www\./i, '')).every((l, i, deux) => l === deux[0]);

export function htmlLien() {
  return `
    <div class="modal-back" id="lienModal" hidden>
      <div class="onb" role="dialog" aria-modal="true" aria-labelledby="lienTitre">
        <div class="inner">
          <h3 id="lienTitre">${t('ihm_lien_titre')}</h3>
          <p class="sub">${t('ihm_lien_sub')}</p>
          <details class="lien-outils" id="lienOutils"><summary id="lienOutilsResume"></summary>
            <div id="lienOutilsListe"></div></details>
          <label class="wifi-f">${t('ihm_lien_url')}
            <span class="lien-champ"><input type="url" id="lienUrl" placeholder="https://" autocomplete="off" spellcheck="false" aria-label="${escAttr(t('ihm_lien_url'))}">
              <button class="lien-coller" id="lienColler" type="button" hidden>${icone('clipboard-paste')}${t('ihm_lien_coller')}</button></span></label>
          <div id="lienResultat"></div>
          <label class="lien-volume" id="lienVolume" hidden><input type="checkbox" id="lienEgaliser">
            <span>${t('ihm_lien_egaliser')}<small>${t('ihm_lien_egaliser_aide')}</small><small>${t('ihm_lien_egaliser_duree')}</small></span></label>
          <div class="sync-prog" id="lienProg" hidden>
            <div class="sync-prog-top"><span id="lienProgLabel"></span><span id="lienProgPct"></span></div>
            <div class="sync-prog-bar"><i id="lienProgFill"></i></div>
            <div class="sync-prog-info"><span id="lienProgTitre"></span></div>
          </div>
          <div class="sync-msg" id="lienMsg" role="status" hidden></div>
          <div class="wifi-actions">
            <button class="opt-btn" id="lienFermer" type="button">${t('ihm_lien_fermer')}</button>
            <button class="sync-btn" id="lienAction" type="button" disabled></button>
          </div>
        </div>
      </div>
    </div>`;
}

// creerImportLien cable la fenetre. avantImport : appele avant d'ecrire des
// medias (arret du lecteur) ; apresImport : au moins une histoire importee.
export function creerImportLien({ q, avantImport, apresImport }) {
  const modal = q('#lienModal'), champ = q('#lienUrl'), resultat = q('#lienResultat');
  // Bouton unique : "Analyser" tant qu'aucune liste ne correspond au lien saisi,
  // puis "Importer".
  const btnAction = q('#lienAction'), btnFermer = q('#lienFermer'), btnColler = q('#lienColler');
  const egaliser = q('#lienEgaliser');
  const prog = q('#lienProg'), msgEl = q('#lienMsg');
  let outils = null;    // EtatOutils, null pendant la verification
  let occupe = '';      // '' | 'outil' | 'analyse' | 'import'
  let analyse = null;   // LienAnalyse
  let termine = false;  // import mene a bout : "Fermer" est mis en avant
  let colle = '';       // lien colle, en attente d'analyse automatique
  let presse = '';      // lien vu dans le presse-papiers, '' si aucun
  const choix = new Set();

  function msg(texte, type) {
    msgEl.hidden = !texte;
    msgEl.textContent = texte || '';
    msgEl.className = 'sync-msg lien-msg' + (type ? ' ' + type : '');
  }

  // ---- outils ----
  function renderOutils() {
    const pret = !!(outils && outils.pret);
    q('#lienOutilsResume').textContent = !outils ? t('ihm_lien_outils_verif') : t(pret ? 'ihm_lien_outils_ok' : 'ihm_lien_outils_requis');
    q('#lienOutilsListe').innerHTML = OUTILS.map(([cle, nom]) => {
      const o = (outils && outils[cle]) || {};
      const etat = o.version ? '<span class="lien-outil-ok">' + icone('check') + esc(o.version) + '</span>'
        : '<span class="lien-outil-ko">' + esc(o.erreur ? msgErreur(o.erreur) : (outils ? t('ihm_lien_outil_absent') : '…')) + '</span>';
      return '<div class="lien-outil"><div class="lien-outil-txt"><b>' + nom + '</b>' + etat
        + (o.chemin ? '<small title="' + escAttr(o.chemin) + '">' + esc(o.chemin) + '</small>' : '') + '</div>'
        + '<button class="opt-btn" type="button" data-outil="' + cle + '"' + (occupe || !outils ? ' disabled' : '') + ' aria-label="' + escAttr(t('ihm_lien_parcourir') + ' ' + nom) + '">'
        + t('ihm_lien_parcourir') + '</button></div>';
    }).join('')
      + '<p class="lien-aide">' + t('ihm_lien_outils_aide') + '</p>'
      + (outils && !outils.moteur_js ? '<p class="lien-aide">' + t('ihm_lien_js') + '</p>' : '');
  }
  async function verifierOutils() {
    outils = null; render();
    try { outils = await OutilsLien(); } catch (e) { outils = { ytdlp: {}, ffmpeg: {}, moteur_js: true, pret: false }; msg(msgErreur(e), 'err'); }
    egaliser.checked = outils.egaliser !== false;
    q('#lienOutils').open = !outils.pret; // replie une fois les deux programmes valides
    render();
  }
  async function choisirOutil(cle) {
    if (occupe) return;
    occupe = 'outil'; msg(''); render();
    try {
      const o = await ChoisirOutil(cle);
      if (o && o.chemin) {
        if (o.version) outils = Object.assign({}, outils, { [cle]: o });
        else msg(msgErreur(o.erreur), 'err'); // programme refuse : le precedent reste enregistre
      }
    } catch (e) { msg(msgErreur(e), 'err'); }
    outils.pret = !!(outils.ytdlp.version && outils.ffmpeg.version);
    occupe = ''; render();
  }

  // ---- liste des videos ----
  function renderResultat() {
    if (!analyse) { resultat.innerHTML = ''; return; }
    const v = analyse.videos;
    const manquantes = analyse.total - v.length;
    resultat.innerHTML = (analyse.playlist
      ? '<div class="lien-tete"><b>' + esc(analyse.titre) + '</b><button class="lien-tout" type="button" id="lienTout">' + t('ihm_lien_tout') + '</button></div>' : '')
      + '<div class="lien-liste">' + v.map((x) => '<label class="lien-video"><input type="checkbox" value="' + escAttr(x.uuid) + '"' + (choix.has(x.uuid) ? ' checked' : '') + '>'
        + '<span class="lien-video-titre">' + esc(x.titre) + (x.deja ? '<small>' + t('ihm_lien_deja') + '</small>' : '') + '</span>'
        + (x.duree ? '<span class="lien-video-duree">' + fmtTemps(x.duree) + '</span>' : '') + '</label>').join('') + '</div>'
      + (manquantes > 0 ? '<p class="lien-aide">' + plur(manquantes, 'ihm_lien_manque_un', 'ihm_lien_manque_n') + '</p>' : '');
  }
  async function analyser() {
    if (occupe || !outils || !outils.pret) return;
    const lien = champ.value.trim();
    if (!lien) { champ.focus(); return; }
    occupe = 'analyse'; analyse = null; termine = false; choix.clear(); msg(''); renderResultat(); render();
    try {
      analyse = await AnalyserLien(lien);
      analyse.videos.forEach((v) => { if (!v.deja) choix.add(v.uuid); });
    } catch (e) { msg(msgErreur(e), 'err'); }
    occupe = ''; renderResultat(); render();
  }

  // Lien colle, non modifie depuis, et d'une seule video : analyse sans attendre
  // le clic. Une playlist, plus longue a lister, reste au choix. Sans effet tant
  // que les outils ne sont pas verifies (ouvrir() rappelle alors la fonction).
  async function analyserColle() {
    if (!colle || occupe || !outils || !outils.pret) return;
    const lien = colle;
    colle = '';
    if (analyse || champ.value !== lien || !estVideoSeule(lien.trim())) return;
    await analyser();
    if (!modal.hidden) (choix.size ? btnAction : champ).focus(); // Entree importe
  }

  // ---- import ----
  function majProg(p) {
    const pct = p.pct >= 0 ? p.pct : 0;
    const conversion = p.phase === 'conversion';
    q('#lienProgLabel').textContent = t(conversion ? 'ihm_lien_conversion' : 'ihm_lien_telechargement', { n: p.n, total: p.total });
    q('#lienProgPct').textContent = conversion || p.pct < 0 ? '' : pct + ' %';
    q('#lienProgFill').style.width = (conversion ? 100 : pct) + '%';
    q('#lienProgTitre').textContent = p.titre;
  }
  async function importer() {
    if (occupe || !analyse || !choix.size) return;
    const uuids = analyse.videos.map((v) => v.uuid).filter((u) => choix.has(u)); // ordre de la playlist
    occupe = 'import'; termine = false; msg(''); majProg({ n: 1, total: uuids.length, titre: '', phase: '', pct: 0 }); render();
    if (avantImport) avantImport();
    try {
      const b = await ImporterLiens(uuids, egaliser.checked);
      const lignes = [];
      if (b.annule) lignes.push(t('ihm_lien_annule'));
      if (b.importes || !b.echecs.length) lignes.push(plur(b.importes, 'ihm_lien_bilan_un', 'ihm_lien_bilan_n'));
      b.echecs.forEach((x) => lignes.push(x.titre + ' : ' + msgErreur(x.erreur)));
      msg(lignes.join('\n'), b.echecs.length ? 'err' : 'ok');
      termine = b.importes > 0 && !b.annule;
      if (b.importes) {
        // Restent cochees les videos non importees, pour reessayer d'un clic.
        const deja = new Set(((await apresImport()) || []).map((h) => h.uuid));
        analyse.videos.forEach((v) => { if (deja.has(v.uuid)) { v.deja = true; choix.delete(v.uuid); } });
      }
    } catch (e) { msg(msgErreur(e), 'err'); }
    occupe = ''; renderResultat(); render();
    if (btnFermer.classList.contains('accent')) btnFermer.focus(); // Entree ferme
  }

  // ---- presse-papiers ----
  async function lirePresse() {
    try { presse = lienDe(await ClipboardGetText()); } catch (_) { presse = ''; /* indisponible : saisie a la main */ }
  }
  // "Coller" : seulement si le presse-papiers contient un autre lien.
  function renderColler() {
    btnColler.hidden = !!occupe || !presse || memeLien(presse, champ.value);
    btnColler.title = presse;
  }
  function lienModifie(parCollage) {
    analyse = null; termine = false; choix.clear(); msg(''); renderResultat(); render();
    colle = parCollage ? champ.value : '';
    analyserColle();
  }
  function collerLien(lien) {
    champ.value = lien;
    champ.focus(); // le focus etait peut-etre sur "Fermer" : Entree doit analyser
    lienModifie(true);
  }

  // ---- etat general ----
  function render() {
    renderOutils();
    renderColler();
    const pret = !!(outils && outils.pret);
    champ.disabled = !!occupe;
    btnAction.disabled = !!occupe || !pret || !(analyse ? choix.size : champ.value.trim());
    btnAction.textContent = occupe === 'analyse' ? t('ihm_lien_analyse_encours')
      : !analyse ? t('ihm_lien_analyser')
        : choix.size > 1 ? t('ihm_lien_importer_n', { n: choix.size }) : t('ihm_lien_importer');
    btnFermer.textContent = t(occupe === 'analyse' || occupe === 'import' ? 'ihm_lien_annuler' : 'ihm_lien_fermer');
    btnFermer.disabled = occupe === 'outil';
    // Videos encore cochees (echecs) : "Importer" reste l'action principale.
    btnFermer.classList.toggle('accent', termine && !occupe && !choix.size);
    q('#lienVolume').hidden = !analyse;
    egaliser.disabled = !!occupe;
    prog.hidden = occupe !== 'import';
    resultat.querySelectorAll('input,button').forEach((el) => { el.disabled = !!occupe; });
  }
  async function ouvrir() {
    analyse = null; termine = false; choix.clear(); champ.value = colle = presse = ''; msg('');
    modal.hidden = false;
    renderResultat();
    champ.focus();
    const verif = verifierOutils();
    await lirePresse();
    if (presse && !champ.value) champ.value = colle = presse;
    render();
    await verif;
    if (modal.hidden || !outils.pret || occupe || analyse) return;
    champ.focus();
    await analyserColle();
  }
  function fermer() { if (!occupe) modal.hidden = true; }

  btnFermer.addEventListener('click', () => {
    if (occupe) { btnFermer.disabled = true; AnnulerImportLien(); } else fermer();
  });
  btnAction.addEventListener('click', () => (analyse ? importer() : analyser()));
  // Lien modifie : la liste affichee n'est plus la sienne, il faut re-analyser.
  champ.addEventListener('input', (e) => lienModifie(e.inputType === 'insertFromPaste'));
  // Coller un lien remplace celui du champ, ou que soit le curseur : apres un
  // import, le suivant se colle sans repasser par le champ. Tout autre texte
  // suit le collage normal.
  document.addEventListener('paste', (e) => {
    if (modal.hidden || occupe) return;
    const p = lienDe(e.clipboardData && e.clipboardData.getData('text/plain'));
    if (!p) return;
    e.preventDefault();
    collerLien(p);
  });
  btnColler.addEventListener('click', () => { if (!occupe && presse) collerLien(presse); });
  // Retour dans Merlinus, peut-etre apres avoir copie un lien ailleurs. Seul le
  // bouton est redessine : un render() ici remplacerait "Parcourir" en plein clic.
  window.addEventListener('focus', async () => {
    if (modal.hidden) return;
    await lirePresse();
    renderColler();
  });
  champ.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); analyser(); } });
  modal.addEventListener('mousedown', (e) => { if (e.target === modal) fermer(); });
  modal.addEventListener('keydown', (e) => { if (e.key === 'Escape') fermer(); });
  q('#lienOutilsListe').addEventListener('click', (e) => {
    const b = e.target.closest('[data-outil]'); if (b) choisirOutil(b.getAttribute('data-outil'));
  });
  // Choix retenu d'une fois sur l'autre ; l'import en cours suit la case, meme si
  // l'enregistrement echoue.
  egaliser.addEventListener('change', () => {
    ReglerEgaliser(egaliser.checked).catch((e) => msg(msgErreur(e), 'err'));
  });
  resultat.addEventListener('change', (e) => {
    if (e.target.checked) choix.add(e.target.value); else choix.delete(e.target.value);
    render();
  });
  resultat.addEventListener('click', (e) => {
    if (!e.target.closest('#lienTout') || !analyse) return;
    const tout = choix.size < analyse.videos.length;
    choix.clear(); if (tout) analyse.videos.forEach((v) => choix.add(v.uuid));
    renderResultat(); render();
  });
  EventsOn('lien:progres', (p) => { if (occupe === 'import') majProg(p); });

  return { ouvrir };
}
