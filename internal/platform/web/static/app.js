// Shared script for every page: the colour theme toggle. Loaded in <head>,
// without defer, so a remembered theme applies before the page is drawn.
// Pages work without it; the toggle stays hidden.
"use strict";

(() => {
  const themes = ["system", "light", "dark"];
  const key = "sms-theme";
  const root = document.documentElement;

  let current = "system";
  try {
    const stored = localStorage.getItem(key);
    if (themes.includes(stored)) current = stored;
  } catch {
    // storage blocked: follow the system setting
  }

  const apply = () => {
    if (current === "system") {
      delete root.dataset.theme;
    } else {
      root.dataset.theme = current;
    }
    const button = document.getElementById("theme-toggle");
    if (button) button.textContent = "Theme: " + current;
  };

  apply();

  document.addEventListener("DOMContentLoaded", () => {
    const button = document.getElementById("theme-toggle");
    if (!button) return;
    apply();
    button.hidden = false;
    button.addEventListener("click", () => {
      current = themes[(themes.indexOf(current) + 1) % themes.length];
      try {
        localStorage.setItem(key, current);
      } catch {
        // storage blocked: apply for this page only
      }
      apply();
    });
  });
})();
