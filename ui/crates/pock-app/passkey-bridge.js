(() => {
  function b64uEnc(buf) {
    const bytes = new Uint8Array(buf);
    let bin = '';
    for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
    return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  }
  function b64uDec(str) {
    const s = String(str || '').replace(/-/g, '+').replace(/_/g, '/');
    const pad = s.length % 4 === 0 ? '' : '='.repeat(4 - (s.length % 4));
    const bin = atob(s + pad);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out;
  }

  function resolveOrigin(apiBase) {
    if (!apiBase) return window.location.origin;
    try {
      return new URL(apiBase, window.location.href).origin;
    } catch (_) {
      return window.location.origin;
    }
  }

  function popupHandoff(targetOrigin, action, bearer) {
    return new Promise((resolve, reject) => {
      const w = 460, h = 580;
      const left = Math.max(0, Math.round(window.screenX + (window.outerWidth - w) / 2));
      const top = Math.max(0, Math.round(window.screenY + (window.outerHeight - h) / 2));
      const params = new URLSearchParams({
        popup_origin: window.location.origin,
        action: action || 'passkey_login',
      });
      // The token goes in the fragment: it never reaches the server's logs.
      const frag = bearer ? '#' + new URLSearchParams({ token: bearer }).toString() : '';
      const url = `${targetOrigin}/auth/desktop-handoff?${params.toString()}${frag}`;
      const pop = window.open(url, 'pock-passkey-auth', `width=${w},height=${h},left=${left},top=${top},popup=yes`);
      if (!pop) {
        reject(new Error('Popup blocked — allow popups for drive.pock.sh to authenticate with Passkey on ' + targetOrigin.replace(/^https?:\/\//, '')));
        return;
      }

      let done = false;
      const cleanup = () => {
        window.removeEventListener('message', onMsg);
        clearInterval(poll);
        clearTimeout(timeout);
      };
      const onMsg = (ev) => {
        if (ev.origin !== targetOrigin || !ev.data || ev.data.type !== 'pock-passkey-handoff') return;
        done = true;
        cleanup();
        try { pop.close(); } catch (_) {}
        if (ev.data.ok === '1' && (ev.data.token || ev.data.id)) {
          resolve(ev.data);
        } else {
          reject(new Error(ev.data.error || 'Passkey handoff failed'));
        }
      };
      window.addEventListener('message', onMsg);
      const poll = setInterval(() => {
        if (!done && pop.closed) {
          done = true;
          cleanup();
          reject(new Error('Passkey sign-in window closed'));
        }
      }, 300);
      const timeout = setTimeout(() => {
        if (!done) {
          done = true;
          cleanup();
          try { pop.close(); } catch (_) {}
          reject(new Error('Passkey sign-in timed out'));
        }
      }, 180000);
    });
  }

  async function apiReq(base, path, bearer, body) {
    const h = { 'Content-Type': 'application/json', 'X-Drive-Request': '1' };
    if (bearer) h['Authorization'] = 'Bearer ' + bearer;
    const r = await fetch((base || '') + path, {
      method: 'POST',
      headers: h,
      credentials: bearer ? 'omit' : 'include',
      body: JSON.stringify(body || {}),
    });
    const txt = await r.text();
    const json = txt ? JSON.parse(txt) : {};
    if (!r.ok) throw new Error(json.message || json.error || ('HTTP ' + r.status));
    return json;
  }

  async function register(apiBase, bearerToken, label) {
    if (!window.PublicKeyCredential || !navigator.credentials) {
      throw new Error('WebAuthn Passkeys require HTTPS or localhost in a modern browser');
    }
    const targetOrigin = resolveOrigin(apiBase);
    if (targetOrigin !== window.location.origin) {
      return await popupHandoff(targetOrigin, 'passkey_register', bearerToken || '');
    }
    const opts = await apiReq(apiBase, '/api/v1/auth/passkeys/register/begin', bearerToken, {});
    const pubKey = {
      challenge: b64uDec(opts.challenge),
      rp: opts.rp,
      user: {
        id: b64uDec(opts.user.id),
        name: opts.user.name,
        displayName: opts.user.displayName,
      },
      pubKeyCredParams: opts.pubKeyCredParams,
      timeout: opts.timeout || 120000,
      authenticatorSelection: opts.authenticatorSelection,
      attestation: opts.attestation || 'none',
    };
    const cred = await navigator.credentials.create({ publicKey: pubKey });
    if (!cred || !cred.response) throw new Error('Passkey creation cancelled');
    // The drive reads the public key from the attestation object itself.
    return await apiReq(apiBase, '/api/v1/auth/passkeys/register/finish', bearerToken, {
      label: label || 'Touch ID / Hardware Passkey',
      cred_id_b64: b64uEnc(cred.rawId),
      client_data_b64: b64uEnc(cred.response.clientDataJSON),
      attestation_object_b64: b64uEnc(cred.response.attestationObject),
    });
  }

  async function login(apiBase) {
    if (!window.PublicKeyCredential || !navigator.credentials) {
      throw new Error('WebAuthn Passkeys require HTTPS or localhost');
    }
    const targetOrigin = resolveOrigin(apiBase);
    if (targetOrigin !== window.location.origin) {
      return await popupHandoff(targetOrigin, 'passkey_login', '');
    }
    const opts = await apiReq(apiBase, '/api/v1/auth/passkeys/login/begin', '', {});
    const cred = await navigator.credentials.get({
      publicKey: {
        challenge: b64uDec(opts.challenge),
        rpId: opts.rpId,
        timeout: opts.timeout || 120000,
        userVerification: opts.userVerification || 'preferred',
      },
    });
    if (!cred || !cred.response) throw new Error('Passkey sign-in cancelled');
    return await apiReq(apiBase, '/api/v1/auth/passkeys/login/finish', '', {
      cred_id_b64: b64uEnc(cred.rawId),
      client_data_b64: b64uEnc(cred.response.clientDataJSON),
      auth_data_b64: b64uEnc(cred.response.authenticatorData),
      signature_b64: b64uEnc(cred.response.signature),
    });
  }

  window.__POCK_PASSKEY__ = { register, login };
})();
