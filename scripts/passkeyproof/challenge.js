// The bytes a passkey signs for an answer: person.Answer.Challenge in Go. Every field goes in with its length in bytes.
const utf8 = s => new TextEncoder().encode(s);
export async function challenge(a) {
    let parts = [utf8('aivoicebus-person-v2 answer\n')];
    for (const f of [a.nonce, a.machine, a.session, a.turn, a.question, String(a.exp), a.text]) {
        const b = utf8(f);
        parts.push(utf8(`${b.length}\n`), b, utf8('\n'));
    }
    const all = new Uint8Array(await new Blob(parts).arrayBuffer());
    return new Uint8Array(await crypto.subtle.digest('SHA-256', all));
}
export const b64 = b => btoa(String.fromCharCode(...new Uint8Array(b)));
export const b64url = b => b64(b).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '');
