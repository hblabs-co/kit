// Passkeys (WebAuthn) — browser half of web/adminauth.Passkeys.
//
// The server answers POST <options URL> with {"options": {"publicKey":
// …}, "state": "…"} and takes the result as a form POST (state,
// credential = the PublicKeyCredential as JSON, name, plus the CSRF
// field and any data-field-* values). This file converts between that
// JSON and the ArrayBuffers navigator.credentials wants, on every
// browser with WebAuthn (no parse*FromJSON needed).
//
// Markup:
//
//   Sign in (a button; hidden where WebAuthn is missing):
//   <button type="button" data-hb-passkey-login
//           data-options="/admin/passkey/login/options" data-action="/admin/passkey/login"
//           data-status="#pk-status">Sign in with a passkey</button>
//
//   Autofill (conditional UI): the email field of the login form gets
//   autocomplete="username webauthn" and data-hb-passkey-autofill; the
//   browser then offers the passkeys in its suggestions. The login
//   button's endpoints are used.
//
//   Add a passkey (signed in, or with a setup token as data-field-t):
//   <button type="button" data-hb-passkey-register
//           data-options="/admin/account/passkeys/options" data-action="/admin/account/passkeys"
//           data-name-input="#pk-name" data-status="#pk-status">Add a passkey</button>
//
// After success the page goes to the answer's "redirect", else to the
// button's data-redirect, else it reloads. Failures put a text into
// the data-status element: the button's data-msg-<code> attribute
// (code: cancelled, unsupported, exists, failed), English otherwise;
// the element gets data-state="error". A "hb-passkey" event (detail
// {ok, code}) bubbles from the button either way.
//
// CSRF: the cookie hbl_csrf (data-csrf-cookie) is posted as _csrf
// (data-csrf-field), like csrf.js does for forms.
//
// window.hbPasskey exposes supported(), login(opts) and register(opts)
// for pages that need their own flow.
(function () {
  "use strict";

  var supported = !!(window.PublicKeyCredential && navigator.credentials && navigator.credentials.create);

  function cookie(name) {
    var parts = document.cookie ? document.cookie.split("; ") : [];
    for (var i = 0; i < parts.length; i++) {
      var kv = parts[i].split("=");
      if (kv[0] === name) return decodeURIComponent(kv.slice(1).join("="));
    }
    return "";
  }

  // ---- base64url <-> ArrayBuffer ----
  function fromB64(s) {
    s = String(s).replace(/-/g, "+").replace(/_/g, "/");
    while (s.length % 4) s += "=";
    var bin = atob(s), out = new Uint8Array(bin.length);
    for (var i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out.buffer;
  }
  function toB64(buf) {
    if (!buf) return undefined;
    var bytes = new Uint8Array(buf), bin = "";
    for (var i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
    return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  }
  function descriptors(list) {
    return (list || []).map(function (d) {
      var o = { type: d.type || "public-key", id: fromB64(d.id) };
      if (d.transports) o.transports = d.transports;
      return o;
    });
  }
  function creationOptions(pk) {
    var o = Object.assign({}, pk);
    o.challenge = fromB64(pk.challenge);
    o.user = Object.assign({}, pk.user, { id: fromB64(pk.user.id) });
    if (pk.excludeCredentials) o.excludeCredentials = descriptors(pk.excludeCredentials);
    return o;
  }
  function requestOptions(pk) {
    var o = Object.assign({}, pk);
    o.challenge = fromB64(pk.challenge);
    if (pk.allowCredentials) o.allowCredentials = descriptors(pk.allowCredentials);
    return o;
  }
  function credentialJSON(c) {
    var r = c.response, resp = { clientDataJSON: toB64(r.clientDataJSON) };
    if (r.attestationObject) {
      resp.attestationObject = toB64(r.attestationObject);
      if (r.getTransports) resp.transports = r.getTransports();
    } else {
      resp.authenticatorData = toB64(r.authenticatorData);
      resp.signature = toB64(r.signature);
      if (r.userHandle) resp.userHandle = toB64(r.userHandle);
    }
    return JSON.stringify({
      id: c.id,
      rawId: toB64(c.rawId),
      type: c.type,
      authenticatorAttachment: c.authenticatorAttachment || undefined,
      clientExtensionResults: c.getClientExtensionResults ? c.getClientExtensionResults() : {},
      response: resp,
    });
  }

  // ---- transport ----
  function post(url, fields, csrf) {
    var body = new URLSearchParams();
    Object.keys(fields || {}).forEach(function (k) { if (fields[k] != null) body.set(k, fields[k]); });
    body.set(csrf && csrf.field || "_csrf", cookie(csrf && csrf.cookie || "hbl_csrf"));
    return fetch(url, {
      method: "POST",
      credentials: "same-origin",
      headers: { "Accept": "application/json" },
      body: body,
    }).then(function (res) {
      return res.json().catch(function () { return {}; }).then(function (data) {
        if (!res.ok) {
          var e = new Error(data.error || "http " + res.status);
          e.code = res.status === 429 ? "rate" : "failed";
          throw e;
        }
        return data;
      });
    });
  }

  function codeOf(err) {
    if (!err) return "failed";
    if (err.code === "rate") return "rate";
    if (err.name === "NotAllowedError" || err.name === "AbortError") return "cancelled";
    if (err.name === "InvalidStateError") return "exists";
    if (err.name === "NotSupportedError" || err.name === "SecurityError") return "unsupported";
    return "failed";
  }

  // login: {options, action, fields, csrf, mediation, signal} → answer.
  function login(o) {
    return post(o.options, o.fields, o.csrf).then(function (begin) {
      var req = { publicKey: requestOptions(begin.options.publicKey) };
      if (o.mediation) req.mediation = o.mediation;
      if (o.signal) req.signal = o.signal;
      return navigator.credentials.get(req).then(function (cred) {
        var f = Object.assign({}, o.fields, { state: begin.state, credential: credentialJSON(cred) });
        return post(o.action, f, o.csrf);
      });
    });
  }

  // register: {options, action, fields, name, csrf} → answer.
  function register(o) {
    return post(o.options, o.fields, o.csrf).then(function (begin) {
      return navigator.credentials.create({ publicKey: creationOptions(begin.options.publicKey) }).then(function (cred) {
        var f = Object.assign({}, o.fields, { state: begin.state, credential: credentialJSON(cred), name: o.name || "" });
        return post(o.action, f, o.csrf);
      });
    });
  }

  window.hbPasskey = { supported: function () { return supported; }, login: login, register: register };

  // ---- declarative wiring ----
  var DEFAULT_MSG = {
    cancelled: "Cancelled. Please try again.",
    unsupported: "This browser or device does not support passkeys.",
    exists: "This device already has a passkey for this account.",
    rate: "Too many attempts. Please wait a moment.",
    failed: "That did not work. Please try again.",
  };

  function fieldsOf(el) {
    var f = {};
    Object.keys(el.dataset).forEach(function (k) {
      if (k.indexOf("field") === 0 && k.length > 5) f[k.charAt(5).toLowerCase() + k.slice(6)] = el.dataset[k];
    });
    return f;
  }
  function csrfOf(el) { return { cookie: el.dataset.csrfCookie, field: el.dataset.csrfField }; }
  function status(el, code) {
    var st = el.dataset.status && document.querySelector(el.dataset.status);
    if (!st) return;
    if (!code) {
      st.textContent = "";
      st.hidden = true;
      st.removeAttribute("data-state");
      return;
    }
    st.textContent = el.getAttribute("data-msg-" + code) || DEFAULT_MSG[code] || DEFAULT_MSG.failed;
    st.hidden = false;
    st.setAttribute("data-state", "error");
  }
  function done(el, data) {
    el.dispatchEvent(new CustomEvent("hb-passkey", { bubbles: true, detail: { ok: true, data: data } }));
    var to = data && data.redirect || el.dataset.redirect;
    if (to) window.location.assign(to);
    else window.location.reload();
  }
  function failed(el, err) {
    var code = codeOf(err);
    el.removeAttribute("aria-busy");
    el.disabled = false;
    status(el, code);
    el.dispatchEvent(new CustomEvent("hb-passkey", { bubbles: true, detail: { ok: false, code: code } }));
  }

  var loginBtn = document.querySelector("[data-hb-passkey-login]");
  var autofill = null; // AbortController of the conditional request

  function startAutofill() {
    var input = document.querySelector("[data-hb-passkey-autofill]");
    if (!supported || !input || !loginBtn || !PublicKeyCredential.isConditionalMediationAvailable) return;
    PublicKeyCredential.isConditionalMediationAvailable().then(function (ok) {
      if (!ok) return;
      autofill = new AbortController();
      login({ options: loginBtn.dataset.options, action: loginBtn.dataset.action, fields: fieldsOf(loginBtn), csrf: csrfOf(loginBtn), mediation: "conditional", signal: autofill.signal })
        .then(function (data) { done(loginBtn, data); })
        .catch(function (err) {
          if (err && err.name === "AbortError") return; // the button took over
          if (codeOf(err) !== "cancelled") failed(loginBtn, err);
        });
    }).catch(function () {});
  }

  document.querySelectorAll("[data-hb-passkey-login], [data-hb-passkey-register]").forEach(function (el) {
    if (!supported) {
      el.hidden = true;
      var alt = el.dataset.unsupported && document.querySelector(el.dataset.unsupported);
      if (alt) alt.hidden = false;
      return;
    }
    el.hidden = false;
    el.addEventListener("click", function (ev) {
      ev.preventDefault();
      if (el.getAttribute("aria-busy") === "true") return;
      el.setAttribute("aria-busy", "true");
      el.disabled = true;
      status(el, "");
      var common = { options: el.dataset.options, action: el.dataset.action, fields: fieldsOf(el), csrf: csrfOf(el) };
      var run;
      if (el.hasAttribute("data-hb-passkey-login")) {
        if (autofill) { autofill.abort(); autofill = null; }
        run = login(common);
      } else {
        var ni = el.dataset.nameInput && document.querySelector(el.dataset.nameInput);
        common.name = ni ? ni.value : "";
        run = register(common);
      }
      run.then(function (data) { done(el, data); }, function (err) { failed(el, err); });
    });
  });

  startAutofill();
})();
