import { useLayoutEffect, useRef } from 'react';
import { useLocation } from 'react-router-dom';

// Where the reader was in a list, kept so that going back can put them there again. Leaving a list
// unmounts it, and its scroll offset goes with it.
//
// KEYED BY HISTORY ENTRY (`location.key`), not by list. A step back in history returns to the same
// entry and so finds its place. Opening the list afresh is a new entry and starts at the top, and so
// is a header Back with a fixed destination. Keying by list would drop a reader into the middle of
// one they had just opened.
//
// ONLY A DEPTH AND AN OFFSET, never the rows. The usual reason to come back is an edit, which can
// rename an item and so re-file it, and the client may not sort: only the server knows the new
// order. Module scope, because a reload is a cold start and rightly begins at the top.
const places = new Map();

// For tests only: every `MemoryRouter` gives its first entry the same key, so one test's place would
// otherwise be restored by the next one's list.
export const resetPlacesForTests = () => places.clear();

// The place to restore, as a ref that is non-null only until it has been. Separate from the hook
// below because a paged list needs the depth BEFORE it loads, and the offset only after.
export const usePendingPlace = () => {
  const { key } = useLocation();
  return useRef(places.get(key) ?? null);
};

// Restores `pending` once the rows are there (a failed load is not ready, so the place survives for
// the retry), and records the place on leaving. `pageCount` is a
// ref to the number of pages open, for a paged list only.
//
// Layout effects, both: the offset must be set before the rows are painted, or the reader sees the
// top of the list first; and it must be read before the list leaves the document, where every
// element's offset is 0.
export const usePlace = (pending, scroller, { isReady, pageCount }) => {
  const { key } = useLocation();

  useLayoutEffect(() => {
    if (!isReady || !pending.current) return;
    scroller.current.scrollTop = pending.current.top;
    pending.current = null;
  }, [isReady, pending, scroller]);

  useLayoutEffect(() => {
    const node = scroller.current;
    return () => {
      // Left again before the restore finished: the skeleton's offset is not the reader's place,
      // and storing it would lose the real one.
      if (pending.current) return;
      const top = node.scrollTop;
      if (top > 0) places.set(key, { pageCount: pageCount?.current ?? 1, top });
      else places.delete(key);
    };
  }, [key, pageCount, pending, scroller]);
};
