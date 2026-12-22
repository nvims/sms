// Break-glass passkey pages: theme toggle, passkey enrolment and sign-in.
// Binary WebAuthn fields travel as base64url JSON; the conversion is done
// here so it works in browsers without PublicKeyCredential.parse*FromJSON.
"use strict";

(() => {
  // ---- Theme: system, light or dark, remembered in this browser. ----
  const themes = ["system", "light", "dark"];
  const root = document.documentElement;

  const applyTheme = (theme) => {
    if (theme === "system") {
      delete root.dataset.theme;
    } else {
      root.dataset.theme = theme;
    }
    const button = document.getElementById("theme-toggle");
    if (button) button.textContent = "Theme: " + theme;
  };

  const storedTheme = () => {
    try {
      const t = localStorage.getItem("sms-theme");
      return themes.includes(t) ? t : "system";
    } catch {
      return "system";
    }
  };

  applyTheme(storedTheme());

  // ---- base64url <-> ArrayBuffer ----
  const fromB64url = (s) => {
    const b64 = s.replace(/-/g, "+").replace(/_/g, "/").padEnd(Math.ceil(s.length / 4) * 4, "=");
    const bin = atob(b64);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out.buffer;
  };

  const toB64url = (buf) => {
    if (!buf) return null;
    const bytes = new Uint8Array(buf);
    let bin = "";
    for (const b of bytes) bin += String.fromCharCode(b);
    return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  };

  const withIds = (list) => (list || []).map((c) => ({ ...c, id: fromB64url(c.id) }));

  // ---- Talking to the server ----
  const post = async (url, body) => {
    const res = await fetch(url, {
      method: "POST",
      credentials: "same-origin",
      headers: body === undefined ? {} : { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    if (!res.ok) {
      let message = "Something went wrong (" + res.status + ").";
      try {
        const data = await res.json();
        if (data && typeof data.error === "string") message = data.error;
      } catch {
        // keep the generic message
      }
      throw new Error(message);
    }
    return res.status === 204 ? null : res.json();
  };

  const credentialJSON = (cred, response) => ({
    id: cred.id,
    rawId: toB64url(cred.rawId),
    type: cred.type,
    authenticatorAttachment: cred.authenticatorAttachment || undefined,
    response,
    clientExtensionResults: cred.getClientExtensionResults ? cred.getClientExtensionResults() : {},
  });

  const enrol = async (token) => {
    const options = await post("/break-glass/enrol/options", { token });
    const pk = options.publicKey;
    pk.challenge = fromB64url(pk.challenge);
    pk.user.id = fromB64url(pk.user.id);
    pk.excludeCredentials = withIds(pk.excludeCredentials);

    const cred = await navigator.credentials.create({ publicKey: pk });
    await post("/break-glass/enrol/finish", credentialJSON(cred, {
      clientDataJSON: toB64url(cred.response.clientDataJSON),
      attestationObject: toB64url(cred.response.attestationObject),
      transports: cred.response.getTransports ? cred.response.getTransports() : [],
    }));
  };

  const signIn = async () => {
    const options = await post("/break-glass/login/options");
    const pk = options.publicKey;
    pk.challenge = fromB64url(pk.challenge);
    pk.allowCredentials = withIds(pk.allowCredentials);

    const cred = await navigator.credentials.get({ publicKey: pk });
    await post("/break-glass/login/finish", credentialJSON(cred, {
      clientDataJSON: toB64url(cred.response.clientDataJSON),
      authenticatorData: toB64url(cred.response.authenticatorData),
      signature: toB64url(cred.response.signature),
      userHandle: toB64url(cred.response.userHandle),
    }));
  };

  document.addEventListener("DOMContentLoaded", () => {
    const themeButton = document.getElementById("theme-toggle");
    if (themeButton) {
      themeButton.addEventListener("click", () => {
        const next = themes[(themes.indexOf(storedTheme()) + 1) % themes.length];
        try {
          localStorage.setItem("sms-theme", next);
        } catch {
          // storage blocked: apply for this page only
        }
        applyTheme(next);
      });
    }

    const page = document.body.dataset.page;
    const start = document.getElementById("start");
    const status = document.getElementById("status");
    if (!start || !status) return;

    const show = (message, isError) => {
      status.textContent = message;
      status.classList.toggle("error", Boolean(isError));
    };

    if (!window.PublicKeyCredential || !navigator.credentials) {
      start.disabled = true;
      show("This browser does not support passkeys.", true);
      return;
    }

    // The enrolment token arrives in the URL fragment, which is never sent
    // to the server. Take it, then remove it from the address bar and history.
    let token = "";
    if (page === "enrol") {
      token = new URLSearchParams(location.hash.slice(1)).get("token") || "";
      history.replaceState(null, "", location.pathname);
      if (!token) {
        start.disabled = true;
        show("This page must be opened from the link printed by `sms breakglass enrol`.", true);
        return;
      }
    }

    start.addEventListener("click", async () => {
      start.disabled = true;
      show("Follow the prompts from your browser or security key…");
      try {
        if (page === "enrol") {
          await enrol(token);
          show("Passkey saved. You can now use break-glass sign-in at /break-glass.");
        } else {
          await signIn();
          show("Signed in.");
          location.assign("/me");
        }
      } catch (err) {
        const message = err && err.name === "NotAllowedError"
          ? "Cancelled, or the passkey was not allowed. Try again."
          : (err && err.message) || "Something went wrong.";
        show(message, true);
        start.disabled = false;
      }
    });
  });
})();
