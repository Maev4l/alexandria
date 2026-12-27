import { useCallback, useLayoutEffect, useRef } from 'react';
import { useLocation, useNavigate } from 'react-router-dom';

// How a screen that has done its one job (a saved form, a deleted item, a cleared record) moves on
// without staying in history behind its destination. Pushing the destination on top made Back
// reopen the spent screen, and put the reader at the top of a list they had been deep inside.
//
// Whoever opens such a screen passes its own path as `openedFrom` in `location.state`: that is the
// entry directly behind. (Not `from`, which is the login redirect's, and holds a location object.)
// When it is also the destination, the way there is a step BACK, which returns to that very entry
// and the place it remembers (see browsePlace.js). Replacing instead would leave the destination
// twice in a row, and a Back that appears to do nothing.
//
// Otherwise the destination takes this screen's place. What is behind has not changed, so
// `openedFrom` is handed on: an item edited from its row and then deleted still finds its list.
export const useLeaveFor = () => {
  const navigate = useNavigate();
  const { key, state } = useLocation();
  const openedFrom = state?.openedFrom;

  // The history entry on screen, or null once this screen is gone.
  const currentKey = useRef(null);
  useLayoutEffect(() => {
    currentKey.current = key;
    return () => {
      currentKey.current = null;
    };
  }, [key]);

  return useCallback(
    (path) => {
      // Called once a write has been answered, and Back stays live meanwhile. A reader who has
      // already left must not be moved: stepping back or replacing would now act on the entry
      // they went to, skipping it or overwriting it.
      if (currentKey.current !== key) return;
      if (openedFrom === path) navigate(-1);
      else navigate(path, { replace: true, state: openedFrom ? { openedFrom } : null });
    },
    [navigate, key, openedFrom],
  );
};
