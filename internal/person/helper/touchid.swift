// aivoicebus-touchid: the person's signing key, kept in the Mac's Secure Enclave.
//
// The key is made inside the Secure Enclave and cannot leave it: the file this program writes holds
// only a blob that the chip itself can use. Using it needs the fingerprint (biometryCurrentSet: there is
// no password fallback, and a finger added later invalidates the key), once per signature.
//
//   check                 prints "ok" when this Mac can do it, else says why (exit 1)
//   gen FILE              makes the key, writes its blob to FILE (mode 0600, never replaced), prints the public key
//   pub FILE              prints the public key of the blob in FILE
//   sign FILE             reads two lines from stdin, base64 of the reason shown in the dialog and
//                         base64 of the bytes to sign, asks for the fingerprint, prints the ASN.1 DER
//                         signature (ECDSA P-256 over the SHA-256 of the bytes) in base64
//
// Public keys are printed as base64 of the 65-byte uncompressed point. Errors go to stderr; exit 3 is
// "the person did not touch the sensor" (cancelled or failed).
import CryptoKit
import Foundation
import LocalAuthentication
import Security

func fail(_ message: String, _ code: Int32 = 1) -> Never {
    FileHandle.standardError.write(Data(("aivoicebus-touchid: " + message + "\n").utf8))
    exit(code)
}

func accessControl() -> SecAccessControl {
    var err: Unmanaged<CFError>?
    guard let ac = SecAccessControlCreateWithFlags(
        nil,
        kSecAttrAccessibleWhenUnlockedThisDeviceOnly,
        [.privateKeyUsage, .biometryCurrentSet],
        &err
    ) else {
        fail("cannot make the access rule: \(err!.takeRetainedValue())")
    }
    return ac
}

func canTouch() -> String? {
    if !SecureEnclave.isAvailable { return "this Mac has no Secure Enclave" }
    var err: NSError?
    if !LAContext().canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: &err) {
        return "Touch ID is not usable here: \(err?.localizedDescription ?? "unknown")"
    }
    return nil
}

func loadKey(_ path: String, context: LAContext?) -> SecureEnclave.P256.Signing.PrivateKey {
    guard let blob = FileManager.default.contents(atPath: path) else { fail("cannot read \(path)") }
    do {
        if let context = context {
            return try SecureEnclave.P256.Signing.PrivateKey(dataRepresentation: blob, authenticationContext: context)
        }
        return try SecureEnclave.P256.Signing.PrivateKey(dataRepresentation: blob)
    } catch {
        fail("\(path) is not a key this Mac's Secure Enclave can use (a finger was added or removed since it was made, or it came from another Mac): \(error)")
    }
}

func b64(_ d: Data) -> String { d.base64EncodedString() }

let args = CommandLine.arguments
guard args.count >= 2 else { fail("usage: check | gen FILE | pub FILE | sign FILE", 2) }

switch args[1] {
case "check":
    if let why = canTouch() { fail(why) }
    print("ok")

case "gen":
    guard args.count == 3 else { fail("usage: gen FILE", 2) }
    if let why = canTouch() { fail(why) }
    let path = args[2]
    if FileManager.default.fileExists(atPath: path) { fail("\(path) exists already: it is never replaced") }
    do {
        let key = try SecureEnclave.P256.Signing.PrivateKey(accessControl: accessControl())
        let fd = open(path, O_WRONLY | O_CREAT | O_EXCL, 0o600)
        if fd < 0 { fail("cannot create \(path)") }
        let blob = key.dataRepresentation
        let written = blob.withUnsafeBytes { write(fd, $0.baseAddress, blob.count) }
        close(fd)
        if written != blob.count { fail("cannot write \(path)") }
        print(b64(key.publicKey.x963Representation))
    } catch {
        fail("cannot make the key: \(error)")
    }

case "pub":
    guard args.count == 3 else { fail("usage: pub FILE", 2) }
    print(b64(loadKey(args[2], context: nil).publicKey.x963Representation))

case "sign":
    guard args.count == 3 else { fail("usage: sign FILE", 2) }
    guard let reasonLine = readLine(strippingNewline: true), let payloadLine = readLine(strippingNewline: true),
          let reasonData = Data(base64Encoded: reasonLine), let payload = Data(base64Encoded: payloadLine),
          let reason = String(data: reasonData, encoding: .utf8), !reason.isEmpty else {
        fail("stdin: two lines, base64 of the reason and base64 of the bytes to sign", 2)
    }
    if let why = canTouch() { fail(why) }
    let context = LAContext()
    context.localizedCancelTitle = "Do not sign"
    // The dialog is the person's last look at what is being signed: no reuse of an earlier touch.
    context.touchIDAuthenticationAllowableReuseDuration = 0
    let done = DispatchSemaphore(value: 0)
    var granted = false
    var reasonWhy = ""
    context.evaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, localizedReason: reason) { ok, error in
        granted = ok
        reasonWhy = error?.localizedDescription ?? ""
        done.signal()
    }
    done.wait()
    if !granted { fail("not signed: \(reasonWhy)", 3) }
    let key = loadKey(args[2], context: context)
    do {
        let sig = try key.signature(for: payload)
        print(b64(sig.derRepresentation))
    } catch {
        fail("not signed: \(error)", 3)
    }

default:
    fail("unknown command \(args[1])", 2)
}
