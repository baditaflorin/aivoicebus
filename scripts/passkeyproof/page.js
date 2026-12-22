import { b64, b64url, challenge } from './challenge.js';

const $ = id => document.getElementById(id);
const el = (tag, text) => { const e = document.createElement(tag); if (text) e.textContent = text; return e; };
const say = (text, bad) => { $('status').textContent = text; $('status').className = bad ? 'bad' : ''; };
const KEY = 'passkeyproof';
let key = JSON.parse(localStorage.getItem(KEY) || 'null');

async function create() {
    const cred = await navigator.credentials.create({ publicKey: {
        rp: { name: 'aivoicebus answers (test)' }, user: { id: crypto.getRandomValues(new Uint8Array(16)), name: 'answers (test)', displayName: 'Answers (test)' },
        challenge: crypto.getRandomValues(new Uint8Array(32)), pubKeyCredParams: [{ type: 'public-key', alg: -7 }],
        authenticatorSelection: { residentKey: 'preferred', userVerification: 'required' } } });
    const point = new Uint8Array(cred.response.getPublicKey()).slice(-65); // the end of the SPKI form is the P-256 point
    const id = [...new Uint8Array(await crypto.subtle.digest('SHA-256', point)).slice(0, 8)].map(x => x.toString(16).padStart(2, '0')).join('');
    key = { cred: b64(cred.rawId), kid: id, pub: b64(point) };
    localStorage.setItem(KEY, JSON.stringify(key));
    showKey();
}
function showKey() {
    $('key').hidden = !key;
    if (!key) return;
    $('command').textContent = `${$('command').dataset.bin} person passkey trust test-passkey ${key.pub} ${location.origin}`;
    $('fp').textContent = key.kid.match(/.{4}/g).join('-');
}

async function answer(t, text) {
    const a = { nonce: b64url(crypto.getRandomValues(new Uint8Array(32))), machine: t.me.split('/')[0], session: t.session, turn: t.turn,
        question: t.question, exp: Math.floor(Date.now() / 1000) + 3600, text };
    const c = await navigator.credentials.get({ publicKey: { challenge: await challenge(a), userVerification: 'required',
        allowCredentials: [{ type: 'public-key', id: Uint8Array.from(atob(key.cred), x => x.charCodeAt(0)) }] } });
    const r = await fetch('/answer', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ to: t.me, text, answer: a, kid: key.kid,
        client_data: b64(c.response.clientDataJSON), auth_data: b64(c.response.authenticatorData), sig: b64(c.response.signature) }) });
    const said = await r.text();
    if (!r.ok) throw new Error(said);
    say('Sent. Waiting for the session to take it…');
    for (let i = 0; i < 30; i++) {
        await new Promise(f => setTimeout(f, 1000));
        const got = await (await fetch(`/reply?id=${encodeURIComponent(said)}`)).text();
        if (got) { say(`The session's computer says: ${got}`, got !== 'delivered'); return refresh(); }
    }
    say('No word from the session yet.', true);
}
const run = f => () => f().catch(e => say(e.message, true));

async function refresh() {
    const turns = await (await fetch('/turns')).json();
    $('turns').replaceChildren(...turns.map(t => {
        const box = el('article'), field = el('textarea'), send = el('button', 'Sign and send');
        field.setAttribute('aria-label', 'Your answer');
        send.disabled = !key;
        send.addEventListener('click', run(async () => { if (field.value.trim()) await answer(t, field.value.trim()); }));
        box.append(el('h2', t.me), el('p', t.question), field, send);
        return box;
    }));
    if (!turns.length) $('turns').textContent = 'No session waits for an answer.';
}
$('create').addEventListener('click', run(create));
$('refresh').addEventListener('click', run(refresh));
showKey(); run(refresh)();
