/* DeployPanel marketing site — small, dependency-free enhancements. */
(function () {
  "use strict";

  var reduceMotion = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;

  /* ---- mobile navigation ------------------------------------------------- */
  var menuToggle = document.querySelector(".menu-toggle");
  var mobileMenu = document.getElementById("mobile-menu");

  function setMenu(open) {
    if (!menuToggle || !mobileMenu) return;
    mobileMenu.style.display = open ? "block" : "none";
    menuToggle.setAttribute("aria-expanded", String(open));
  }

  if (menuToggle && mobileMenu) {
    menuToggle.addEventListener("click", function () {
      setMenu(!(mobileMenu.style.display === "block"));
    });

    mobileMenu.addEventListener("click", function (event) {
      if (event.target.tagName === "A") {
        setMenu(false);
      }
    });

    window.addEventListener("resize", function () {
      if (window.innerWidth > 700) {
        mobileMenu.style.display = "";
        menuToggle.setAttribute("aria-expanded", "false");
      }
    });
  }

  /* ---- copy the terminal command -------------------------------------- */
  var copyButton = document.querySelector(".copy-btn");

  function copyText(text) {
    if (navigator.clipboard && window.isSecureContext) {
      return navigator.clipboard.writeText(text);
    }
    return new Promise(function (resolve, reject) {
      var area = document.createElement("textarea");
      area.value = text;
      area.setAttribute("readonly", "");
      area.style.position = "fixed";
      area.style.opacity = "0";
      document.body.appendChild(area);
      area.select();
      try {
        document.execCommand("copy") ? resolve() : reject(new Error("copy failed"));
      } catch (error) {
        reject(error);
      } finally {
        document.body.removeChild(area);
      }
    });
  }

  if (copyButton) {
    copyButton.addEventListener("click", function () {
      var target = document.querySelector(".terminal-body");
      if (!target) return;
      var text = target.textContent.replace(/\n{3,}/g, "\n\n").trim() + "\n";

      copyText(text).then(function () {
        copyButton.textContent = "Copied";
        copyButton.classList.add("copied");
        window.setTimeout(function () {
          copyButton.textContent = "Copy";
          copyButton.classList.remove("copied");
        }, 1800);
      }).catch(function () {
        copyButton.textContent = "Press Ctrl+C";
        window.setTimeout(function () {
          copyButton.textContent = "Copy";
        }, 2600);
      });
    });
  }

  /* ---- reveal on scroll -------------------------------------------------- */
  if (!reduceMotion && "IntersectionObserver" in window) {
    var revealTargets = document.querySelectorAll(
      ".feature-card, .sec-list li, .shield-card, .compare-table tr, " +
      ".section-head, .gs-copy, .gs-terminal"
    );

    var observer = new IntersectionObserver(function (entries) {
      entries.forEach(function (entry) {
        if (!entry.isIntersecting) return;
        entry.target.classList.add("in");
        observer.unobserve(entry.target);
      });
    }, { threshold: 0.12, rootMargin: "0px 0px -40px 0px" });

    revealTargets.forEach(function (element) {
      element.classList.add("reveal");
      observer.observe(element);
    });
  }
})();