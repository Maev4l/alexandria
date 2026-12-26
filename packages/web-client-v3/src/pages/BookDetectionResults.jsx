import { useCallback, useEffect, useState } from 'react';
import { useLocation, useNavigate, useParams } from 'react-router-dom';
import AppHeader from '@/components/AppHeader.jsx';
import FlowMarks from '@/components/imprint/FlowMarks.jsx';
import InkSquares from '@/components/imprint/InkSquares.jsx';
import PlateButton from '@/components/imprint/PlateButton.jsx';
import VolumeFrame from '@/components/imprint/VolumeFrame.jsx';
import { detectionApi, itemsApi } from '@/api';
import { useCollectionName } from '@/lib/useCollectionName.js';
import { useFilingSession } from '@/state/FilingSessionContext.jsx';
import { useToast } from '@/state/ToastContext.jsx';

// The identifying input lives in the QUERY, never `location.state`: a cold
// load — a reload, a PWA restart, a shared URL — must re-run detection from `?isbn=` and land
// the reader exactly where they were, still filing into the same collection if `?collectionId=`
// is present. Detection is a side-effect-free read, so re-running it here is safe even though
// AddBook already ran it once before navigating; this screen never trusts a value handed to it
// any other way.
const BookDetectionResults = () => {
  const { libraryId } = useParams();
  const navigate = useNavigate();
  const location = useLocation();
  const params = new URLSearchParams(location.search);
  const isbn = params.get('isbn') ?? '';
  const collectionId = params.get('collectionId') ?? undefined;

  const [status, setStatus] = useState('loading');
  // `null` once `ready` means the ISBN is unknown to the book sources.
  const [book, setBook] = useState(null);
  const [errorMessage, setErrorMessage] = useState(null);
  const collectionName = useCollectionName(libraryId, collectionId);
  const [isSaving, setIsSaving] = useState(false);
  // Filing was completely silent before this: the POST succeeded, the app replaced back to the
  // capture screen, and the DOM there was textually identical to a fresh arrival. A reader could
  // not tell "saved, next please" from "something bounced me back" — and would not report it,
  // because there is nothing to point at. Every other mutation in this app already confirms
  // (lend, return, delete, collection delete, clear history); capture was the only one that did
  // not, so this closes an inconsistency with our own convention rather than an outside one.
  const { confirm } = useToast();
  // The toast answers the LAST item and auto-dismisses after four seconds. The tally accumulates
  // and stays, which is what answers "where did I get to?" at item ten.
  const { filedCount, recordFiled } = useFilingSession();
  const [saveError, setSaveError] = useState(null);

  const load = useCallback((allowFastPath = true) => {
    if (!isbn) {
      // No ISBN in the query at all is not a detection failure — there was never a code to look
      // up (e.g. this URL was typed or edited by hand, or bookmarked mid-flow). `guard()` in
      // routes.jsx checks only that a user is signed in, not that the query it lands on makes
      // sense, so this is a genuinely reachable dead end, not a theoretical one. Redirected back
      // to AddBook with one shared, type-agnostic message (`NO_INPUT_MESSAGE`,
      // `src/lib/addFlowState.js`) rather than shown inline here — the same construction
      // VideoDetectionResults uses for its own identical case, so "this results route has no
      // input to resolve" reads as one meaning across both flows rather than two invented
      // stories. `replace: true` so the dead-end entry does not linger in history.
      const back = new URLSearchParams();
      if (collectionId) back.set('collectionId', collectionId);
      const qs = back.toString();
      navigate(`/libraries/${libraryId}/add/book${qs ? `?${qs}` : ''}`, {
        replace: true,
        state: { noInput: true },
      });
      return;
    }
    // The fast path: AddBook already ran this exact lookup and handed its answer over via
    // `state`. Used ONLY when `forIsbn` matches the ISBN this render is showing — an unmatched
    // or absent tag falls through to a real fetch, so a stale entry can never answer the wrong
    // code. The `book` key must be there too: history outlives an update of the app, and an
    // entry written by an earlier version carries the same tag without it, which would read as
    // "no match" for a book nobody looked for.
    // `allowFastPath` is turned off by `Try again`, so a retry is always a real fetch — see
    // VideoDetectionResults, where a retry re-serving tagged results as fresh was a shipped
    // defect. This screen cannot reach that state today (state only ever arrives after a
    // SUCCESSFUL detection, so the tag never matches while `status` is 'error'), but a safety that
    // holds only because of the current call order is one refactor from not holding.
    if (allowFastPath && location.state?.forIsbn === isbn && 'book' in location.state) {
      setBook(location.state.book);
      setErrorMessage(null);
      setStatus('ready');
      return;
    }
    setStatus('loading');
    setErrorMessage(null);
    detectionApi
      .book(isbn)
      .then((response) => {
        setBook(response?.detectedBooks?.[0] ?? null);
        setStatus('ready');
      })
      .catch((err) => {
        setErrorMessage(err.message);
        setStatus('error');
      });
  // `navigate` sits in this dependency chain and the chain drives a FETCH, so this quietly
  // depends on `useNavigate()` returning a stable reference across renders. It does under
  // react-router-dom 7, and this reliance predates the history fix rather than arriving with it —
  // but an upgrade that destabilised it would reintroduce a refetch loop in PRODUCTION, not only
  // in a test, and the symptom (repeated /detections calls) is one a reader would never report as
  // a bug. Written here rather than only in the test that first tripped over it.
  }, [isbn, libraryId, collectionId, navigate, location.state]);

  useEffect(() => {
    load();
  }, [load]);

  const manualEntryPath = () => {
    const p = new URLSearchParams({ isbn });
    if (collectionId) p.set('collectionId', collectionId);
    return `/libraries/${libraryId}/items/new/book?${p}`;
  };

  const onConfirm = async () => {
    setSaveError(null);
    setIsSaving(true);
    try {
      await itemsApi.createBook(libraryId, {
        title: book.title,
        summary: book.summary,
        authors: book.authors ?? [],
        isbn: book.isbn || isbn,
        // Truthiness, never presence: an empty string must degrade the same way an absent
        // `pictureUrl` does rather than being sent to the API as a real address.
        pictureUrl: book.pictureUrl || null,
        collectionId: collectionId ?? null,
        order: null,
      });
      // Cataloguing is a batch activity (PRODUCT.md): loop back to AddBook for the next scan,
      // carrying the same collection, rather than exiting the flow after one item.
      //
      // `replace: true` is load-bearing, not cosmetic: this results page is SPENT the instant the
      // book above is saved — it answers with an item that already exists — so pushing
      // a new history entry on top of it leaves it reachable by pressing back from the capture
      // screen this loop lands on. Ten items in, that is ten back-steps to reach anything real.
      // Replacing it means the capture screen's own explicit "back goes to the library" (below)
      // is the only route away from here, in one step, regardless of how many items the session
      // has already catalogued.
      confirm(`${book.title} filed`);
      recordFiled();
      const p = collectionId ? `?collectionId=${encodeURIComponent(collectionId)}` : '';
      navigate(`/libraries/${libraryId}/add/book${p}`, { replace: true });
    } catch (err) {
      setSaveError(err.message);
    } finally {
      setIsSaving(false);
    }
  };

  return (
    <div className="flex h-dvh flex-col bg-paper">
      {/* A relative step, not an explicit destination: reached only from AddBook, whether that
          screen was pushed fresh from the library or is itself the loop's replaced entry (see
          onConfirm's own comment) — both cases leave AddBook directly behind this screen in
          history, so `-1` is correct for every in-app path here. (A cold, deep-linked load has
          no predecessor at all rather than a variable one; that is a separate, pre-existing
          property of `navigate(-1)` shared by most of this app's back buttons, not something this
          fix's post-save loop introduced or is scoped to touch.) */}
      <AppHeader title="Book results" onBack={() => navigate(-1)} search={false} />
      <main
        data-scroll-region
        className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-4 pb-[max(1rem,env(safe-area-inset-bottom))]"
      >
        <h1 className="sr-only">Book results</h1>

        {/* Shared with AddBook, AddVideo and VideoDetectionResults — see FilingInto.jsx for why
            this is a component now rather than a fourth copy of the same markup. */}
        <FlowMarks collectionName={collectionName} filedCount={filedCount} />

        {status === 'error' && (
          <div role="alert" className="mb-4 border-t-2 border-out bg-paper-deep p-4 text-ink">
            <p className="text-sm">{errorMessage}</p>
            {/* `() => load(false)`, never a bare `onClick={load}`: the click event would arrive
                as `allowFastPath` and read truthy. */}
            <PlateButton variant="secondary" className="mt-4" onClick={() => load(false)}>
              Try again
            </PlateButton>
          </div>
        )}

        {status === 'loading' && (
          <p className="caps text-xs font-bold text-ink-soft" aria-busy="true">
            Looking it up
            <InkSquares />
          </p>
        )}

        {/* The mono face is reserved for numerals; `data-mark` is check:browser's hook for the
            resolved font-family, same convention as "filing-into-name". */}
        {status !== 'loading' && isbn && (
          <p data-mark="lookup-code" className="num mb-4 text-[13px] text-ink-soft">
            {isbn}
          </p>
        )}

        {status === 'ready' && book && (
          <div className="flex gap-4">
            {/* `|| null` collapses an empty `pictureUrl` into the absent case: an empty image
                source resolves against the page URL and draws the broken-image glyph. */}
            <VolumeFrame item={{ picture: book.pictureUrl || null }} size="result" />
            {/* The column stretches to the cover's height and the button sits at its foot, so
                the button stays in one place from one scanned book to the next and only moves
                when the title and authors are taller than the cover. Nothing is cut: this is
                where the reader checks that the book is the one in their hand. */}
            <div className="flex min-w-0 flex-1 flex-col items-start">
              <p className="text-[22px] font-bold leading-[1.15] text-ink [overflow-wrap:anywhere]">
                {book.title}
              </p>
              {book.authors?.length > 0 && (
                <p className="mt-1 text-sm text-ink-soft [overflow-wrap:anywhere]">
                  {book.authors.join(', ')}
                </p>
              )}
              {/* Nothing is written before the reader presses this. It is the primary plate:
                  filing is this flow's only write. */}
              <div className="mt-auto pt-4">
                <PlateButton disabled={isSaving} onClick={onConfirm}>
                  {isSaving ? 'Saving' : 'Use this'}
                </PlateButton>
              </div>
            </div>
          </div>
        )}

        {/* Above the summary, so a failed save is read next to the button that caused it. */}
        {saveError && (
          <p role="alert" className="mt-4 border-t-2 border-out bg-paper-deep p-4 text-sm text-ink">
            {saveError}
          </p>
        )}

        {status === 'ready' && book?.summary && (
          <div className="mt-4 border-t-2 border-ink pt-4">
            {/* Only the start: enough to recognise the book. The rest is on its own page once
                saved. */}
            <p data-mark="result-summary" className="line-clamp-6 text-sm text-ink">
              {book.summary}
            </p>
          </div>
        )}

        {status === 'ready' && !book && (
          <div className="mt-4 border-2 border-ink p-8 text-center">
            <p className="caps text-xs font-bold text-ink-soft">No match found</p>
            <PlateButton
              variant="secondary"
              className="mt-4"
              onClick={() => navigate(manualEntryPath())}
            >
              Enter by hand
            </PlateButton>
          </div>
        )}
      </main>
    </div>
  );
};

export default BookDetectionResults;
