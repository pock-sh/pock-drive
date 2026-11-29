import Foundation
import LocalAuthentication

let reason = CommandLine.arguments.count > 1 ? CommandLine.arguments[1] : "Unlock Pock Drive with Touch ID"
let ctx = LAContext()
ctx.localizedFallbackTitle = "Use Mac Password"

var err: NSError?
let policy: LAPolicy = ctx.canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: &err)
    ? .deviceOwnerAuthenticationWithBiometrics
    : .deviceOwnerAuthentication

let sem = DispatchSemaphore(value: 0)
var ok = false
var errMsg = ""

ctx.evaluatePolicy(policy, localizedReason: reason) { success, evalErr in
    ok = success
    if let e = evalErr {
        errMsg = e.localizedDescription
    }
    sem.signal()
}

sem.wait()
if ok {
    print("OK")
    exit(0)
} else {
    fputs("ERR: \(errMsg)\n", stderr)
    exit(1)
}
