package httpapi

import (
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/pock-sh/pock-drive/api/internal/core"
)

func (h *Server) enableVaultFolder(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	var in struct {
		SaltB64        string `json:"salt_b64"`
		VerifyTokenB64 string `json:"verify_token_b64"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	out, err := h.S.EnableVaultFolder(r.Context(), a, chi.URLParam(r, "id"), in.SaltB64, in.VerifyTokenB64)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (h *Server) getVaultFolder(w http.ResponseWriter, r *http.Request) {
	out, err := h.S.GetVaultFolder(r.Context(), ActorFrom(r.Context()), chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Server) listVaultFolders(w http.ResponseWriter, r *http.Request) {
	items, err := h.S.ListVaultFolders(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Server) deleteVaultFolder(w http.ResponseWriter, r *http.Request) {
	if err := h.S.DeleteVaultFolder(r.Context(), ActorFrom(r.Context()), chi.URLParam(r, "id")); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Server) passkeyRegisterBegin(w http.ResponseWriter, r *http.Request) {
	opts, err := h.S.BeginPasskeyRegister(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, opts)
}

func (h *Server) passkeyRegisterFinish(w http.ResponseWriter, r *http.Request) {
	var in core.PasskeyRegisterFinishIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	rec, err := h.S.FinishPasskeyRegister(r.Context(), ActorFrom(r.Context()), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, rec)
}

func (h *Server) passkeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	opts, err := h.S.BeginPasskeyLogin(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, opts)
}

func (h *Server) passkeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	var in core.PasskeyLoginFinishIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	u, err := h.S.FinishPasskeyLogin(r.Context(), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	// The same as a password sign-in: a session for the browser and a
	// sign-in token for the desktop app, both with the session lifetime.
	sid, err := h.S.CreateSession(r.Context(), core.Actor{User: u, Channel: "web", IP: clientIP(r), Agent: r.UserAgent()}, u, h.Cfg.SessionLifetime)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	tok, exp, err := h.S.IssueSignInToken(r.Context(), u, "Passkey sign-in", h.Cfg.SessionLifetime)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.S.TouchLastSeen(r.Context(), u.ID)
	h.setSession(w, sid)
	doc, _ := h.S.SignedServerDocument(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"user":             u,
		"token":            tok,
		"token_expires_at": exp.UTC(),
		"server":           doc,
	})
}

func (h *Server) listPasskeys(w http.ResponseWriter, r *http.Request) {
	items, err := h.S.ListPasskeys(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Server) deletePasskey(w http.ResponseWriter, r *http.Request) {
	if err := h.S.DeletePasskey(r.Context(), ActorFrom(r.Context()), chi.URLParam(r, "id")); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Server) notifyPeerP2PDrop(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PeerServerID string `json:"peer_server_id"`
		TargetHandle string `json:"target_handle"`
		Code         string `json:"code"`
		FileName     string `json:"file_name"`
		FileSize     int64  `json:"file_size"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	if err := h.S.NotifyPeerP2PDrop(r.Context(), ActorFrom(r.Context()), in.PeerServerID, in.TargetHandle, in.Code, in.FileName, in.FileSize); err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// peerNotifyLimiter caps the drop notices one peer server may deliver a
// minute (each becomes an inbox item here).
var peerNotifyLimiter = newLimiter(30, time.Minute)

func (h *Server) receivePeerP2PNotifyS2S(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "read body failed"})
		return
	}
	peer, err := h.S.VerifyS2SRequest(r.Context(), r, body)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if !peerNotifyLimiter.allow(peer.ServerID) {
		w.Header().Set("Retry-After", "60")
		h.fail(w, r, core.ErrRateLimited)
		return
	}
	var in struct {
		FromHandle     string `json:"from_handle"`
		TargetHandle   string `json:"target_handle"`
		Code           string `json:"code"`
		FileName       string `json:"file_name"`
		FileSize       int64  `json:"file_size"`
		SourceEndpoint string `json:"source_endpoint"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	it, err := h.S.ReceivePeerP2PNotify(r.Context(), peer, in.FromHandle, in.TargetHandle, in.Code, in.FileName, in.FileSize, in.SourceEndpoint)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, it)
}

func (h *Server) listFederatedInbox(w http.ResponseWriter, r *http.Request) {
	items, err := h.S.ListFederatedInbox(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Server) markFederatedInboxRead(w http.ResponseWriter, r *http.Request) {
	if err := h.S.MarkFederatedInboxRead(r.Context(), ActorFrom(r.Context()), chi.URLParam(r, "id")); err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Server) issueDesktopMountToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Label string `json:"label"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	tok, davURL, exp, err := h.S.IssueDesktopMountToken(r.Context(), ActorFrom(r.Context()), in.Label, h.Cfg.SessionLifetime)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	sftpPort := 0
	if h.SFTPPortFn != nil {
		sftpPort = h.SFTPPortFn()
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"token":      tok,
		"dav_url":    davURL,
		"sftp_port":  sftpPort,
		"expires_at": exp.UTC(),
	})
}

func (h *Server) adminSetUserDisabled(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid user id"})
		return
	}
	var in struct {
		Disabled bool `json:"disabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	if err := h.S.AdminSetUserDisabled(r.Context(), ActorFrom(r.Context()), id, in.Disabled); err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "disabled": in.Disabled})
}

func (h *Server) adminDeleteUser(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid user id"})
		return
	}
	if err := h.S.AdminDeleteUser(r.Context(), ActorFrom(r.Context()), id); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// desktopAuthHandoff serves a native-looking dark auth page for Pock Drive.app loopback handoff
// supporting WebAuthn Passkey (Touch ID / YubiKey) Sign-In, Passkey Registration, and Password Sign-In.
func (h *Server) desktopAuthHandoff(w http.ResponseWriter, r *http.Request) {
	cb := strings.TrimSpace(r.URL.Query().Get("callback"))
	popupOrigin := strings.TrimSpace(r.URL.Query().Get("popup_origin"))
	if popupOrigin != "" {
		if !h.isTrustedCredentialOrigin(popupOrigin) {
			http.Error(w, "Untrusted popup_origin", http.StatusForbidden)
			return
		}
		cb = ""
	} else {
		cbURL, cbErr := url.Parse(cb)
		cbHost := ""
		cbPort := 0
		if cbErr == nil {
			cbHost = strings.ToLower(cbURL.Hostname())
			if ps := cbURL.Port(); ps != "" {
				if n, err := strconv.Atoi(ps); err == nil {
					cbPort = n
				}
			}
		}
		if cbErr != nil || cbURL.Scheme != "http" || cbURL.User != nil || (cbHost != "127.0.0.1" && cbHost != "localhost") || cbPort < 1024 || cbPort > 65535 {
			http.Error(w, "Invalid desktop callback URL (must be http://127.0.0.1:<port> or http://localhost:<port>)", http.StatusBadRequest)
			return
		}
	}
	action := strings.TrimSpace(r.URL.Query().Get("action"))
	if action == "" {
		action = "passkey_login"
	}
	tok := strings.TrimSpace(r.URL.Query().Get("token"))
	doc, _ := h.S.SignedServerDocument(r.Context())
	srvName := "Pock Drive"
	srvID := ""
	if doc != nil {
		if doc.DisplayName != "" {
			srvName = doc.DisplayName
		}
		srvID = doc.ServerID
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	page := `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Pock Drive — Desktop Authentication</title>
<style>
  *{box-sizing:border-box;margin:0;padding:0}
  body{min-height:100vh;display:flex;align-items:center;justify-content:center;background:radial-gradient(900px 500px at 50% 0%,rgba(16,185,129,.16),transparent 65%),#111110;color:#f4f3f1;font-family:-apple-system,BlinkMacSystemFont,"Inter",system-ui,sans-serif;padding:24px}
  .card{width:420px;background:#1a1917;border:1px solid rgba(255,255,255,.1);border-radius:16px;padding:28px;box-shadow:0 24px 64px rgba(0,0,0,.6);display:flex;flex-direction:column;gap:14px}
  .eyebrow{font-family:ui-monospace,Menlo,monospace;font-size:11px;color:#34d399;letter-spacing:.1em;text-transform:uppercase}
  h1{font-size:21px;font-weight:700}
  .sub{font-size:13px;color:#9a9892;line-height:1.45}
  .btn{width:100%;padding:12px 16px;border-radius:10px;border:1px solid transparent;font-size:14px;font-weight:600;cursor:pointer;transition:.15s}
  .btn-primary{background:#10b981;color:#052e16}.btn-primary:hover{background:#34d399}
  .btn-out{background:rgba(255,255,255,.04);border-color:rgba(255,255,255,.12);color:#f4f3f1}
  input{width:100%;padding:10px 12px;border-radius:9px;background:#121211;border:1px solid rgba(255,255,255,.12);color:#f4f3f1;font-size:13.5px}
  .status{font-family:ui-monospace,Menlo,monospace;font-size:12px;padding:10px 12px;border-radius:8px;background:#121211;color:#a7f3d0;min-height:40px;word-break:break-word}
  .err{color:#fca5a5}
  .row{display:flex;flex-direction:column;gap:8px}
</style></head><body>
<div class="card">
  <div class="eyebrow">Pock Drive Desktop Handoff</div>
  <h1>` + html.EscapeString(srvName) + `</h1>
  <div class="sub">Server ID: <code>` + html.EscapeString(srvID) + `</code><br>Authenticate with Touch ID / YubiKey Passkey or password to return seamlessly to Pock Drive.app.</div>
  <div id="status" class="status">Ready — click below to authenticate with Touch ID / YubiKey.</div>
  <div class="row" id="actions"></div>
  <details style="margin-top:4px"><summary style="cursor:pointer;font-size:12px;color:#9a9892">Or sign in with username &amp; password</summary>
    <div class="row" style="margin-top:10px">
      <input id="u" placeholder="Username or email" autocomplete="username">
      <input id="p" type="password" placeholder="Password" autocomplete="current-password">
      <button class="btn btn-out" id="pw-btn">Sign in &amp; Return to Desktop App</button>
    </div>
  </details>
</div>
<script>
const CB = ` + fmtJSONString(cb) + `;
const POPUP_ORIGIN = ` + fmtJSONString(popupOrigin) + `;
const ACTION = ` + fmtJSONString(action) + `;
// The desktop app passes its token in the fragment, which never reaches the
// server or its logs; the query parameter is the older form.
const TOK = new URLSearchParams(location.hash.slice(1)).get('token') || ` + fmtJSONString(tok) + `;
if (location.hash) history.replaceState(null, '', location.pathname + location.search);
const stEl = document.getElementById('status');
const actEl = document.getElementById('actions');
function setSt(msg, isErr) { stEl.textContent = msg; stEl.className = 'status' + (isErr ? ' err' : ''); }
function b64uEnc(buf){const b=new Uint8Array(buf);let s='';for(let i=0;i<b.length;i++)s+=String.fromCharCode(b[i]);return btoa(s).replace(/\+/g,'-').replace(/\//g,'_').replace(/=+$/,'');}
function b64uDec(str){const s=String(str||'').replace(/-/g,'+').replace(/_/g,'/');const p=s.length%4===0?'':'='.repeat(4-s.length%4);const bin=atob(s+p);const o=new Uint8Array(bin.length);for(let i=0;i<bin.length;i++)o[i]=bin.charCodeAt(i);return o;}
async function postJSON(path, body, bearer){
  const h={'Content-Type':'application/json','X-Drive-Request':'1'}; if(bearer) h['Authorization']='Bearer '+bearer;
  const r=await fetch(path,{method:'POST',headers:h,credentials:bearer?'omit':'include',body:JSON.stringify(body||{})});
  const t=await r.text(); const j=t?JSON.parse(t):{};
  if(!r.ok) throw new Error(j.message||j.error||('HTTP '+r.status));
  return j;
}
function finishToDesktop(params){
  if (POPUP_ORIGIN && window.opener) {
    setSt('Authenticated! Returning to Pock Drive...');
    window.opener.postMessage({ type: 'pock-passkey-handoff', ...params }, POPUP_ORIGIN);
    setTimeout(() => window.close(), 120);
    return;
  }
  const u = new URL(CB);
  for(const [k,v] of Object.entries(params)) u.searchParams.set(k, v||'');
  setSt('Authenticated! Returning to Pock Drive.app...');
  window.location.href = u.toString();
}
async function doPasskeyLogin(){
  try{
    setSt('Waiting for Touch ID / YubiKey...');
    const opts = await postJSON('/api/v1/auth/passkeys/login/begin', {});
    const cred = await navigator.credentials.get({publicKey:{challenge:b64uDec(opts.challenge),rpId:opts.rpId,timeout:120000,userVerification:'preferred'}});
    const out = await postJSON('/api/v1/auth/passkeys/login/finish', {
      cred_id_b64: b64uEnc(cred.rawId),
      client_data_b64: b64uEnc(cred.response.clientDataJSON),
      auth_data_b64: b64uEnc(cred.response.authenticatorData),
      signature_b64: b64uEnc(cred.response.signature),
    });
    finishToDesktop({ok:'1', action:'passkey_login', token:out.token, user:(out.user&&(out.user.username||out.user.email))||''});
  }catch(e){ setSt('Passkey error: '+e.message, true); }
}
async function doPasskeyRegister(){
  try{
    setSt('Touch your Mac Touch ID or YubiKey to register passkey...');
    const opts = await postJSON('/api/v1/auth/passkeys/register/begin', {}, TOK);
    const cred = await navigator.credentials.create({publicKey:{
      challenge:b64uDec(opts.challenge), rp:opts.rp,
      user:{id:b64uDec(opts.user.id), name:opts.user.name, displayName:opts.user.displayName},
      pubKeyCredParams:opts.pubKeyCredParams, timeout:120000, authenticatorSelection:opts.authenticatorSelection,
      attestation:opts.attestation||'none'
    }});
    const rec = await postJSON('/api/v1/auth/passkeys/register/finish', {
      label:'Mac Touch ID / Desktop Passkey',
      cred_id_b64:b64uEnc(cred.rawId),
      client_data_b64:b64uEnc(cred.response.clientDataJSON),
      attestation_object_b64:b64uEnc(cred.response.attestationObject),
    }, TOK);
    finishToDesktop({ok:'1', action:'passkey_register', id:rec.id});
  }catch(e){ setSt('Register error: '+e.message, true); }
}
document.getElementById('pw-btn').onclick = async () => {
  try{
    setSt('Signing in...');
    const out = await postJSON('/auth/login', {username:document.getElementById('u').value, password:document.getElementById('p').value, issue_token:true});
    finishToDesktop({ok:'1', action:'password_login', token:out.token, user:document.getElementById('u').value});
  }catch(e){ setSt('Login failed: '+e.message, true); }
};
if(ACTION === 'passkey_register'){
  const b=document.createElement('button'); b.className='btn btn-primary'; b.textContent='Register Touch ID / YubiKey Passkey'; b.onclick=doPasskeyRegister; actEl.appendChild(b);
  setTimeout(doPasskeyRegister, 350);
} else {
  const b=document.createElement('button'); b.className='btn btn-primary'; b.textContent='Sign in with Passkey (Touch ID / YubiKey)'; b.onclick=doPasskeyLogin; actEl.appendChild(b);
  setTimeout(doPasskeyLogin, 350);
}
</script></body></html>`
	_, _ = w.Write([]byte(page))
}

func fmtJSONString(s string) string {
	b, _ := json.Marshal(s)
	out := strings.ReplaceAll(string(b), "\u2028", "\\u2028")
	out = strings.ReplaceAll(out, "\u2029", "\\u2029")
	return out
}
