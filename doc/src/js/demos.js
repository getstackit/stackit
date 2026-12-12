const cinema = document.querySelector(".cinema");
if (cinema) {
  const video = cinema.querySelector("video");
  const chooser = cinema.querySelector(".chooser");
  const labels = {
    create: "Create two dependent Git branches",
    review: "Amend the parent and restack the child",
    preview: "Preview two stacked pull requests",
  };
  chooser.hidden = false;
  for (const button of chooser.querySelectorAll("button")) {
    button.addEventListener("click", () => {
      const scene = button.dataset.scene;
      chooser.querySelector('[aria-pressed="true"]').setAttribute("aria-pressed", "false");
      button.setAttribute("aria-pressed", "true");
      video.setAttribute("aria-label", labels[scene]);
      video.poster = `assets/demos/${scene}.png`;
      video.src = `assets/demos/${scene}.mp4`;
      video.play().catch(() => {}); // Native controls remain available.
    });
  }
}

document.addEventListener("click", (event) => {
  const block = event.target.closest("[data-md-type=copy]")?.closest(".highlight");
  if (block?.querySelector("code")?.textContent.trim() === "brew install getstackit/tap/stackit") {
    window.umami?.track("copy-install");
  }
});
