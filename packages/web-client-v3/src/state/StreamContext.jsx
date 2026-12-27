import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { itemsApi } from '@/api';
import { replaceById } from '@/lib/replaceById.js';
import { appendPage, toLetterRuns } from '@/lib/stream';

// A per-library paged stream. Pages append in the SERVER's order and are never re-sorted:
// the client's only job is to derive bucket labels.
//
// `initialPageCount` is how many pages the FIRST load fetches, for a reader returning to a list
// they had already scrolled into. They land in one commit: rows appearing page by page would leave
// nothing at the reader's offset to scroll back to until the last one arrived.
export const useStream = (libraryId, { initialPageCount = 1 } = {}) => {
  const [entries, setEntries] = useState([]);
  const [nextToken, setNextToken] = useState(null);
  const [isLoading, setIsLoading] = useState(true);
  const [isAppending, setIsAppending] = useState(false);
  const [isComplete, setIsComplete] = useState(false);
  const [error, setError] = useState(null);
  // Guards against a scroll event firing loadMore twice before the first request settles.
  const inFlight = useRef(false);
  // How deep the stream on screen is. A ref: nothing renders it, it is only read on leaving.
  const pageCount = useRef(0);
  // A ref, so a changed value never refetches the stream. Spent by the first load that SUCCEEDS: a
  // failed one leaves it for the retry, which would otherwise reload one page and lose the place.
  const firstLoadPages = useRef(initialPageCount);

  const load = useCallback(
    async (token, count = 1) => {
      if (inFlight.current) return;
      inFlight.current = true;
      setError(null);
      try {
        const pages = [];
        let cursor = token;
        // One after the other, because each page's token comes from the one before it.
        do {
          const page = await itemsApi.list(libraryId, { nextToken: cursor });
          pages.push(page?.items ?? []);
          cursor = page?.nextToken ?? null;
        } while (cursor && pages.length < count);
        firstLoadPages.current = 1;
        pageCount.current = (token ? pageCount.current : 0) + pages.length;
        setEntries((current) =>
          pages.reduce((stream, items) => appendPage(stream, items), token ? current : []),
        );
        setNextToken(cursor);
        setIsComplete(!cursor);
      } catch (err) {
        setError(err.message);
      } finally {
        inFlight.current = false;
        setIsLoading(false);
        setIsAppending(false);
      }
    },
    [libraryId],
  );

  useEffect(() => {
    setEntries([]);
    setNextToken(null);
    setIsComplete(false);
    setIsLoading(true);
    load(null, firstLoadPages.current);
  }, [load]);

  const loadMore = useCallback(() => {
    if (!nextToken || inFlight.current) return;
    setIsAppending(true);
    load(nextToken);
  }, [load, nextToken]);

  const refresh = useCallback(() => {
    setIsLoading(true);
    return load(null, firstLoadPages.current);
  }, [load]);

  const COLLECTION = 2;

  // Re-read ONE item and swap it in place, including inside a collection board. Reaching for
  // refresh() after every lend, return or edit sent the reader back to page one: in a 1000-item
  // library, returning a book filed under M put them at the top of the stream. refresh() is for
  // pull-to-refresh, where losing your place is what was asked for.
  const patchItem = useCallback(
    async (itemId) => {
      const fresh = await itemsApi.get(libraryId, itemId);
      setEntries((current) =>
        current.map((entry) => {
          if (entry.id === itemId) return fresh;
          if (entry.type !== COLLECTION) return entry;
          const items = entry.items ?? [];
          if (!items.some((member) => member.id === itemId)) return entry;
          return { ...entry, items: replaceById(items, fresh) };
        }),
      );
    },
    [libraryId],
  );

  // A deleted item is gone; there is nothing to re-read. Drop it where it stands rather than
  // reloading the stream around it.
  const dropItem = useCallback((itemId) => {
    setEntries((current) =>
      current
        .filter((entry) => entry.id !== itemId)
        .map((entry) =>
          entry.type === COLLECTION && entry.items
            ? { ...entry, items: entry.items.filter((member) => member.id !== itemId) }
            : entry,
        ),
    );
  }, []);

  const runs = useMemo(
    () => toLetterRuns(entries, { complete: isComplete }),
    [entries, isComplete],
  );

  return {
    entries,
    runs,
    isLoading,
    isAppending,
    isComplete,
    error,
    pageCount,
    loadMore,
    refresh,
    patchItem,
    dropItem,
  };
};
