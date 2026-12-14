(() => {
  const button = document.querySelector(".nav-toggle");
  const nav = document.querySelector("#nav");
  if (!button || !nav) return;

  const closeGroups = except => {
    nav.querySelectorAll(".nav-group[open]").forEach(group => {
      if (group !== except) group.removeAttribute("open");
    });
  };

  const closeNavigation = () => {
    closeGroups();
    button.setAttribute("aria-expanded", "false");
    nav.classList.remove("is-open");
  };

  button.addEventListener("click", () => {
    const open = button.getAttribute("aria-expanded") !== "true";
    button.setAttribute("aria-expanded", String(open));
    nav.classList.toggle("is-open", open);
    if (!open) closeGroups();
  });

  nav.addEventListener("click", event => {
    const summary = event.target.closest(".nav-group > summary");
    if (summary) {
      const group = summary.parentElement;
      // Keep the disclosure model simple: only one top-level menu is open.
      window.requestAnimationFrame(() => {
        if (group.open) closeGroups(group);
      });
      return;
    }
    if (event.target.closest("a")) closeNavigation();
  });

  document.addEventListener("keydown", event => {
    if (event.key !== "Escape") return;
    const hadOpenGroup = nav.querySelector(".nav-group[open]");
    closeNavigation();
    if (hadOpenGroup && button.getClientRects().length) button.focus();
  });

  document.addEventListener("click", event => {
    if (!event.target.closest(".nav-wrap")) closeNavigation();
  });
})();