# Messages from the person: the fingerprint mark

## The problem

Every session on a Mac signs its messages with that Mac's key, a plain file in `~/.config/aivoicebus`. A signature
therefore says "this Mac sent it", never "the person was there": an agent that a web page or a file talked into
it, or any other program running as you, signs exactly as well as you do. A line such as "requested by the user on the
other Mac" proves nothing, because anyone can type it.

## What a person mark is

A key that lives in the Secure Enclave of a Mac with Touch ID, made so that:

- it cannot leave the chip: the file on disk (`person.key`) is a blob only that Mac's Secure Enclave can use;
- it signs only after your fingerprint, once per signature, with no password fallback (`biometryCurrentSet`), and a
  finger added later invalidates it;
- the macOS dialog shows the start of the text being signed.

`aivoicebus say --to TARGET "text"` builds the message, shows you the text, asks for your finger, and sends it with a
last line `[person v1 KEY-ID TIME SIGNATURE]`. The signature covers the message's id, sender, target, reply-to, kind,
priority and text, so it is good for that message only and cannot be moved onto another or onto changed words.

A reader accepts a mark only when (a) the message itself verified as signed by its machine and (b) the mark verifies
against a key you enrolled on that reader. Then the header line ends in
`[FROM THE PERSON: verified by fingerprint, NAME]` and the mark line is taken off the text. A mark that does not
verify is shown as `[PERSON MARK NOT VALID: why]`, never as the real one. A body that writes either tag itself has it
lowercased: the tags are drawn by the program, on the header line, and nowhere else.

The mark travels in the body, so nodes and older clients carry it unchanged. An older reader sees an odd last line.

## Setting it up

On each Mac with Touch ID, in a terminal (not through an agent):

```sh
aivoicebus person init            # builds the helper (needs the developer tools once), makes the key, enrols it here
aivoicebus person test            # asks for your finger, signs a made-up challenge, checks it, sends nothing
aivoicebus person show            # prints the line to type on your other machines
```

Then on every machine that should believe that Mac (Macs, Linux servers, workers), typed by you:

```sh
aivoicebus person trust NAME PUBLIC-KEY     # asks you to type the fingerprint it shows; on a Mac with its own key it also asks for your finger
aivoicebus person list                      # the keys this machine believes
aivoicebus person untrust NAME              # a lost or replaced Mac
```

Compare the fingerprint on both screens, and carry the key by hand: a key that came over the bus proves nothing. A
machine with no Touch ID (a Mac mini, a server) can read marks once it has enrolled the keys, but cannot sign.

## What it does not do

- It does not protect a machine on which someone already runs code as you from enrolling their own key on that machine
  (the list is a file in your home directory; the enrolment commands ask for your finger, a direct edit does not).
  It stops a *message* from being taken for yours, which is the attack over the bus.
- A program that runs as you can still ask for a signature of *its own* text. It cannot make you touch the sensor, and the
  dialog shows the text, but a touch you did not expect is a no. `say` prints the text first, so a dialog that appears
  with no `say` of yours behind it is not yours to approve.
- It does not replace `aivoicebus approve` (the passphrase) for write-mode workers, and agents are still never to run
  `approve`, `deny`, `approver`, `resume`, `held` or `unhold`.
- Someone with your finger and your unlocked Mac can sign. That is a physical problem.
