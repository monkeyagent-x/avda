import { flushSync } from "react-dom";

type ViewTransitionDocument = Document & {
  startViewTransition?: (updateCallback: () => void) => { finished: Promise<void> };
};

type TransitionUpdate = {
  update: () => void;
  before?: () => void;
  after?: () => void;
  fallback?: () => void;
  scope?: "media-image";
};

/** Run a small, meaningful state change through the browser's View Transition API when available. */
export function transitionView({ update, before, after, fallback = update, scope }: TransitionUpdate) {
  if (typeof document === "undefined" || typeof window === "undefined") {
    fallback();
    return;
  }

  const transitionDocument = document as ViewTransitionDocument;
  if (!transitionDocument.startViewTransition || window.matchMedia("(prefers-reduced-motion: reduce)").matches) {
    fallback();
    return;
  }

  const clearScope = () => {
    if (scope === "media-image") document.documentElement.classList.remove("avda-media-preview-transition");
  };

  try {
    if (scope === "media-image") document.documentElement.classList.add("avda-media-preview-transition");
    if (before) flushSync(before);
    const transition = transitionDocument.startViewTransition(() => flushSync(update));
    if (after || scope) {
      const finish = () => {
        try { if (after) flushSync(after); } catch { /* The owning view may have unmounted. */ }
        finally { clearScope(); }
      };
      void transition.finished.then(finish, finish);
    }
  } catch {
    try {
      fallback();
    } finally {
      if (after) {
        try { flushSync(after); } catch { /* The owning view may have unmounted. */ }
      }
      clearScope();
    }
  }
}
