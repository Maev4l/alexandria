import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ToastProvider } from '@/state/ToastContext.jsx';
import { collectionsApi, detectionApi, itemsApi } from '@/api';

vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal();
  return {
    ...actual,
    detectionApi: { ...actual.detectionApi, book: vi.fn() },
    itemsApi: { ...actual.itemsApi, createBook: vi.fn() },
    collectionsApi: { ...actual.collectionsApi, get: vi.fn() },
  };
});

// A `LocationProbe` can see WHERE a navigation landed, but `location` carries no trace of HOW —
// push and replace produce an identical `location` object. Recording the real `navigate` calls
// (still forwarded to the genuine hook, so the app behaves exactly as it does today) is the only
// way to assert `replace: true` rather than merely the destination, which is the whole point of
// the post-save-loop test below: a push there is the defect this file exists to catch.
//
// The wrapper MUST be memoized on the real navigate reference: the real hook returns a stable
// function across renders, and this component's own `load` is a `useCallback` that lists
// `navigate` in its dependencies. An unmemoized wrapper hands out a fresh function identity every
// render, which retriggers the `useEffect(() => { load(); }, [load])` that follows it — an
// infinite refetch loop that silently exhausts a test's `mockOnce` queue and crashes a LATER,
// unrelated test with "Cannot read properties of undefined (reading 'then')". Caught by running
// this suite, not reasoned out in advance.
const navigateCalls = [];
vi.mock('react-router-dom', async (importOriginal) => {
  const actual = await importOriginal();
  const { useMemo } = await import('react');
  return {
    ...actual,
    useNavigate: () => {
      const realNavigate = actual.useNavigate();
      return useMemo(
        () => (...args) => {
          navigateCalls.push(args);
          return realNavigate(...args);
        },
        [realNavigate],
      );
    },
  };
});

const BookDetectionResults = (await import('./BookDetectionResults.jsx')).default;

const LocationProbe = () => {
  const location = useLocation();
  return (
    <p>
      landed:{location.pathname}
      {location.search} state:{location.state === null ? 'none' : JSON.stringify(location.state)}
    </p>
  );
};

// `state` needs the OBJECT form of `initialEntries`, not a path string, so a query string and
// router state can coexist on the same entry — the exact shape the fast-path cases below need,
// and the one VideoDetectionResults.test.jsx already learned it had to use.
const renderPage = (search, state) =>
  render(
    <MemoryRouter
      initialEntries={[
        state
          ? { pathname: '/libraries/lib-1/add/book/results', search: search ?? '', state }
          : `/libraries/lib-1/add/book/results${search ?? ''}`,
      ]}
    >
      <ToastProvider>
      <Routes>
        <Route path="/libraries/:libraryId/add/book/results" element={<BookDetectionResults />} />
        <Route path="/libraries/:libraryId/add/book" element={<LocationProbe />} />
        <Route path="/libraries/:libraryId/items/new/book" element={<LocationProbe />} />
      </Routes>
      </ToastProvider>
    </MemoryRouter>,
  );

// The one book the API answers with: no `error` key, and `pictureUrl` only when there is a cover.
const BOOK = {
  id: '9782070408504',
  title: 'Le Petit Prince',
  authors: ['Antoine de Saint-Exupéry'],
  summary: 'S’il vous plaît... dessine-moi un mouton.',
  pictureUrl: '/mock-thumbnails/cover-2.webp',
  isbn: '9782070408504',
  source: 'BnF, Google',
};

const answer = (overrides = {}) =>
  vi.mocked(detectionApi.book).mockResolvedValue({ detectedBooks: [{ ...BOOK, ...overrides }] });

const summaryPart = () => document.querySelector('[data-mark="result-summary"]');
const useThis = () => screen.getByRole('button', { name: /use this/i });

beforeEach(() => {
  vi.mocked(detectionApi.book).mockReset();
  vi.mocked(itemsApi.createBook).mockReset().mockResolvedValue({ id: 'new-item' });
  vi.mocked(collectionsApi.get).mockReset().mockResolvedValue(null);
  navigateCalls.length = 0;
});

describe('BookDetectionResults', () => {
  it("takes its own name rather than the stub row's wordmark", async () => {
    vi.mocked(detectionApi.book).mockResolvedValue({ detectedBooks: [] });
    render(
      <MemoryRouter initialEntries={['/libraries/lib-1/add/book/results?isbn=9780000000000']}>
        <ToastProvider>
        <Routes>
          <Route path="/libraries/:libraryId/add/book/results" element={<BookDetectionResults />} />
        </Routes>
        </ToastProvider>
      </MemoryRouter>,
    );
    await screen.findByRole('button', { name: /enter by hand/i });
    // See AddBook.test.jsx's identical assertion and its own comment for why this must be
    // scoped to the header rather than a page-wide `getByText`/`getAllByText`: the sr-only <h1>
    // is permanent and independent of `<AppHeader>`'s `title` prop, so an unscoped query cannot
    // tell "title shown" apart from "title dropped, h1 still there" (fix round 1, finding 2).
    const header = within(document.querySelector('header'));
    expect(header.getByText('Book results')).toBeInTheDocument();
    expect(header.queryByText(/alexandria/i)).not.toBeInTheDocument();
  });

  it('re-runs detection from the query on mount — the cold-load contract', async () => {
    answer();
    renderPage('?isbn=9782070408504');
    expect(await screen.findByText('Le Petit Prince')).toBeInTheDocument();
    expect(detectionApi.book).toHaveBeenCalledWith('9782070408504');
  });

  it('shows one book with its cover, title, authors and summary, and one Use this', async () => {
    answer({ authors: ['Brian Wood', 'Riccardo Burchielli'] });
    renderPage('?isbn=9782070408504');
    expect(await screen.findByText('Le Petit Prince')).toBeInTheDocument();
    expect(screen.getByRole('presentation')).toHaveAttribute('src', BOOK.pictureUrl);
    expect(screen.getByText('Brian Wood, Riccardo Burchielli')).toBeInTheDocument();
    expect(summaryPart()).toHaveTextContent(BOOK.summary);
    expect(screen.getAllByRole('button', { name: /use this/i })).toHaveLength(1);
    expect(screen.queryByRole('list')).not.toBeInTheDocument();
    // `source` is for diagnosis only, and editing belongs to the saved book's own page.
    expect(screen.queryByText(/bnf|google/i)).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /edit/i })).not.toBeInTheDocument();
    expect(screen.queryByRole('link', { name: /edit/i })).not.toBeInTheDocument();
  });

  it('takes the first book only', async () => {
    // An API that has not been updated yet may still answer with several.
    vi.mocked(detectionApi.book).mockResolvedValue({
      detectedBooks: [BOOK, { ...BOOK, id: 'other', title: 'Autre ouvrage' }],
    });
    renderPage('?isbn=9782070408504');
    expect(await screen.findByText('Le Petit Prince')).toBeInTheDocument();
    expect(screen.queryByText('Autre ouvrage')).not.toBeInTheDocument();
    expect(screen.getAllByRole('button', { name: /use this/i })).toHaveLength(1);
  });

  it.each([
    ['empty', { summary: '' }],
    ['missing', { summary: undefined }],
  ])('leaves the summary part out when the summary is %s', async (_label, overrides) => {
    answer(overrides);
    renderPage('?isbn=9782070408504');
    await screen.findByText('Le Petit Prince');
    expect(summaryPart()).toBeNull();
  });

  it.each([
    ['empty', { pictureUrl: '' }],
    ['missing', { pictureUrl: undefined }],
  ])('shows the empty frame when the cover address is %s', async (_label, overrides) => {
    answer(overrides);
    renderPage('?isbn=9782070408504');
    await screen.findByText('Le Petit Prince');
    expect(screen.queryByRole('presentation')).not.toBeInTheDocument();
    // The frame itself stays, so the button does not move for a book without a cover.
    expect(document.querySelector('main .border-ink.h-\\[198px\\]')).not.toBeNull();
  });

  it('prints the looked-up code once, in the mono', async () => {
    answer();
    renderPage('?isbn=9782070408504');
    await screen.findByText('Le Petit Prince');
    const code = screen.getByText('9782070408504');
    expect(code.className).toContain('num');
    expect(code.dataset.mark).toBe('lookup-code');
  });

  it.each([
    ['an empty list', { detectedBooks: [] }],
    ['no list at all', {}],
  ])('offers manual entry with the ISBN filled in when the answer is %s', async (_label, response) => {
    vi.mocked(detectionApi.book).mockResolvedValue(response);
    renderPage('?isbn=9780000000000&collectionId=c1');
    expect(await screen.findByText(/no match found/i)).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /use this/i })).not.toBeInTheDocument();
    expect(screen.queryByRole('presentation')).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: /enter by hand/i }));
    expect(
      await screen.findByText(
        'landed:/libraries/lib-1/items/new/book?isbn=9780000000000&collectionId=c1 state:none',
      ),
    ).toBeInTheDocument();
  });

  it('prints the failure with Try again, which searches again', async () => {
    vi.mocked(detectionApi.book).mockRejectedValueOnce(new Error('Something went wrong on our side.'));
    renderPage('?isbn=9999999999999');
    expect(await screen.findByRole('alert')).toHaveTextContent(/something went wrong/i);
    expect(screen.queryByText(/no match found/i)).not.toBeInTheDocument();

    answer();
    await userEvent.click(screen.getByRole('button', { name: /try again/i }));
    expect(await screen.findByText('Le Petit Prince')).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(detectionApi.book).toHaveBeenCalledTimes(2);
  });

  it('shows the squares while looking it up', () => {
    vi.mocked(detectionApi.book).mockReturnValue(new Promise(() => {}));
    renderPage('?isbn=9782070408504');
    const waiting = screen.getByText('Looking it up');
    expect(waiting.querySelector('[data-mark="ink-squares"]')).not.toBeNull();
    expect(waiting).toHaveAttribute('aria-busy', 'true');
  });

  it('prints FILING INTO with the collection name, never uppercased, surviving the whole session (no toast)', async () => {
    answer();
    vi.mocked(collectionsApi.get).mockResolvedValue({ id: 'c1', name: 'Blake et Mortimer', itemCount: 4 });
    renderPage('?isbn=1&collectionId=c1');
    expect(await screen.findByText(/^filing into$/i)).toBeInTheDocument();
    // The name sits in its own <span>, so a selector-scoped query is what finds it.
    const name = screen.getByText('Blake et Mortimer', {
      selector: '[data-mark="filing-into-name"]',
    });
    expect(name.className).toContain('normal-case');
  });

  it('prints no FILING INTO mark at all when the session is standalone', async () => {
    answer();
    renderPage('?isbn=1');
    await screen.findByText('Le Petit Prince');
    expect(screen.queryByText(/filing into/i)).not.toBeInTheDocument();
    expect(collectionsApi.get).not.toHaveBeenCalled();
  });

  it('writes nothing until the reader presses Use this, then loops back to AddBook via replace', async () => {
    answer();
    renderPage('?isbn=9782070408504&collectionId=c1');
    await screen.findByText('Le Petit Prince');
    expect(itemsApi.createBook).not.toHaveBeenCalled();

    await userEvent.click(useThis());

    expect(itemsApi.createBook).toHaveBeenCalledWith('lib-1', {
      title: BOOK.title,
      summary: BOOK.summary,
      authors: BOOK.authors,
      isbn: BOOK.isbn,
      pictureUrl: BOOK.pictureUrl,
      collectionId: 'c1',
      order: null,
    });
    expect(
      await screen.findByText('landed:/libraries/lib-1/add/book?collectionId=c1 state:none'),
    ).toBeInTheDocument();
    // A `push` would leave the spent results page reachable by pressing back from the capture
    // screen it loops to, and the destination alone cannot tell the two apart.
    const loopNavigation = navigateCalls.find(([path]) =>
      path.startsWith('/libraries/lib-1/add/book?'),
    );
    expect(loopNavigation?.[1]).toEqual(expect.objectContaining({ replace: true }));
  });

  it('confirms the save, so filing is never silent', async () => {
    answer();
    renderPage('?isbn=1');
    await screen.findByText('Le Petit Prince');
    await userEvent.click(useThis());
    // Scoped to the toast's own hook: the title is also on the screen being left.
    expect(
      await screen.findByText(/le petit prince/i, { selector: '[data-toast]' }),
    ).toBeInTheDocument();
  });

  it('reads Saving, disabled, while the save runs, and a second press sends nothing', async () => {
    answer();
    vi.mocked(itemsApi.createBook).mockReturnValue(new Promise(() => {}));
    renderPage('?isbn=1');
    await screen.findByText('Le Petit Prince');
    await userEvent.click(useThis());
    const saving = screen.getByRole('button', { name: 'Saving' });
    expect(saving).toBeDisabled();
    await userEvent.click(saving);
    expect(itemsApi.createBook).toHaveBeenCalledTimes(1);
  });

  it('prints a failed save between the button and the summary, and lets the reader press again', async () => {
    answer();
    vi.mocked(itemsApi.createBook).mockRejectedValueOnce(new Error('That request was not accepted.'));
    renderPage('?isbn=1');
    await userEvent.click(await screen.findByRole('button', { name: /use this/i }));
    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent(/that request was not accepted/i);
    expect(screen.queryByText(/^landed:/)).not.toBeInTheDocument();
    expect(useThis().compareDocumentPosition(alert)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    expect(alert.compareDocumentPosition(summaryPart())).toBe(Node.DOCUMENT_POSITION_FOLLOWING);

    await userEvent.click(useThis());
    expect(itemsApi.createBook).toHaveBeenCalledTimes(2);
  });

  it.each([
    ['a book', BOOK],
    ['no book', null],
  ])('uses what was handed over (%s) without a second request', async (_label, book) => {
    // Mocked so that a second request fails on the assertion rather than on an unmocked call.
    answer();
    renderPage('?isbn=9782070408504', { book, forIsbn: '9782070408504' });
    expect(
      await screen.findByText(book ? 'Le Petit Prince' : /no match found/i),
    ).toBeInTheDocument();
    expect(detectionApi.book).not.toHaveBeenCalled();
  });

  it('ignores a book handed over for a DIFFERENT ISBN than the query', async () => {
    answer({ title: 'Nouveau titre' });
    renderPage('?isbn=9782070404209', { book: BOOK, forIsbn: '9782070408504' });
    expect(await screen.findByText('Nouveau titre')).toBeInTheDocument();
    expect(screen.queryByText('Le Petit Prince')).not.toBeInTheDocument();
    expect(detectionApi.book).toHaveBeenCalledWith('9782070404209');
  });

  // A phone keeps history across an update of the app: an entry written by the previous client
  // has `candidates` and no `book`, which must not read as "no match".
  it('searches again when the history entry has no book key', async () => {
    answer();
    renderPage('?isbn=9782070408504', { candidates: [BOOK], forIsbn: '9782070408504' });
    expect(await screen.findByText('Le Petit Prince')).toBeInTheDocument();
    expect(detectionApi.book).toHaveBeenCalledWith('9782070408504');
  });

  // Fix round 1 (task 19): a bare `/add/book/results` with no `?isbn=` used to show this inline
  // ("No ISBN was carried through...") rather than redirect. Unified with VideoDetectionResults'
  // identical case — a results route reached with no identifying input at all is the same
  // situation on both flows, and `routes.jsx`'s `guard()` makes it a genuinely reachable dead end
  // (typed, edited, or bookmarked-mid-flow URL), not a theoretical one.
  it('redirects to AddBook with the shared no-input state when nothing was carried through', async () => {
    renderPage('');
    expect(
      await screen.findByText('landed:/libraries/lib-1/add/book state:{"noInput":true}'),
    ).toBeInTheDocument();
    expect(detectionApi.book).not.toHaveBeenCalled();
  });

  it('carries the collection into the same redirect', async () => {
    renderPage('?collectionId=c1');
    expect(
      await screen.findByText(
        'landed:/libraries/lib-1/add/book?collectionId=c1 state:{"noInput":true}',
      ),
    ).toBeInTheDocument();
  });
});
