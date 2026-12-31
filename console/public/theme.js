// Sets the theme before the page is drawn. next-themes looks after it from then on.
(() => {
  let theme = "system";
  try {
    theme = localStorage.getItem("isotope-theme") ?? theme;
  } catch {
    // Storage is off. The system's theme it is.
  }
  if (theme === "system") theme = matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  document.documentElement.classList.add(theme);
})();
