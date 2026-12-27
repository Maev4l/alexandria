import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useNavigate } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { renderApp, stubFetch } from '@/test/appHarness.jsx';
import { resetPlacesForTests } from '@/lib/browsePlace.js';
import { resetMockState } from '../tools/mock-api.js';
import { TERM_MIXED } from '../tools/mock-search.js';

vi.mock('@/auth/AuthContext.jsx', () => ({
  useAuth: () => ({ user: { id: 'OWNER1', initials: 'JR', email: 'jr@example.com', approved: true } }),
}));

// Where Back leads is a property of the whole history stack, so it is only observable through
// the real route table: a screen mounted alone shows where it navigates, never what it leaves
// behind it.
beforeEach(() => {
  resetMockState();
  resetPlacesForTests();
  stubFetch();
});
afterEach(() => vi.unstubAllGlobals());

const header = () => within(document.querySelector('header'));
const back = () => userEvent.click(header().getByRole('button', { name: 'Back' }));
const scroller = () => document.querySelector('[data-stream-scroller]');
const rows = () => document.querySelectorAll('[data-stream-scroller] a[href*="/items/"]').length;

const saveNewTitle = async () => {
  const title = await screen.findByLabelText(/^title/i);
  await userEvent.clear(title);
  await userEvent.type(title, 'Retitled');
  await userEvent.click(screen.getByRole('button', { name: /save changes/i }));
};

// Item detail is the only screen carrying this link.
const onDetail = (libraryName = 'Fiction') =>
  screen.findByRole('link', { name: new RegExp(libraryName, 'i') });

const editFromRow = async (title) => {
  await userEvent.click(await screen.findByRole('button', { name: `Actions for ${title}` }));
  await userEvent.click(await screen.findByRole('button', { name: 'Edit' }));
};

describe('Back after saving an edit never returns to the edit form', () => {
  it.each([
    ['book', 'Aurore', 'lib-fiction', 'Fiction'],
    ['film', 'Chinatown', 'lib-films', 'Films'],
  ])('returns to the list when the %s was edited from the list', async (_type, title, libraryId, libraryName) => {
    renderApp(`/libraries/${libraryId}`);
    await editFromRow(title);
    await saveNewTitle();
    await onDetail(libraryName);

    await back();

    await waitFor(() => expect(scroller()).not.toBeNull());
    expect(screen.queryByRole('button', { name: /save changes/i })).toBeNull();
  });

  // The second Back is the point: replacing the form with a second copy of the detail screen
  // would satisfy the first and leave the reader pressing Back on a screen that does not change.
  it('returns to the list in ONE step when the item was edited from its detail screen', async () => {
    renderApp('/libraries/lib-fiction');
    await userEvent.click(await screen.findByRole('link', { name: /aurore/i }));
    await onDetail();
    await userEvent.click(await screen.findByRole('button', { name: 'Edit' }));
    await saveNewTitle();
    await onDetail();

    await back();

    await waitFor(() => expect(scroller()).not.toBeNull());
  });

  it('returns to the search results when the item was edited from them', async () => {
    renderApp(`/search?q=${TERM_MIXED}`);
    const [actions] = await screen.findAllByRole('button', { name: /^Actions for / });
    await userEvent.click(actions);
    await userEvent.click(await screen.findByRole('button', { name: 'Edit' }));
    await saveNewTitle();
    await waitFor(() => expect(screen.queryByRole('button', { name: /save changes/i })).toBeNull());

    await back();

    await waitFor(() => expect(header().getByText('Search')).toBeInTheDocument());
  });
});

describe('Back after any other write never returns to the spent screen', () => {
  it.each([
    ['book', 'Add a book', 'New book'],
    ['video', 'Add a film', 'New film'],
  ])('returns to the capture screen once a %s is filed by hand', async (kind, captureTitle, formTitle) => {
    renderApp(`/libraries/lib-fiction/add/${kind}`);
    await userEvent.click(await screen.findByText(/enter by hand/i));
    // The film capture screen has a Title field of its own, so wait for the form's screen.
    await waitFor(() => expect(header().getByText(formTitle)).toBeInTheDocument());
    await userEvent.type(await screen.findByLabelText(/^title/i), 'Filed by hand');
    const form = document.querySelector('form');
    await userEvent.click(form.querySelector('button[type="submit"]'));
    await waitFor(() => expect(document.querySelector('form')).toBeNull());

    await back();

    await waitFor(() => expect(header().getByText(captureTitle)).toBeInTheDocument());
  });

  it('returns to the list in ONE step once the lending history is cleared', async () => {
    renderApp('/libraries/lib-fiction');
    await userEvent.click(await screen.findByRole('link', { name: /le grand sommeil/i }));
    await userEvent.click(await screen.findByRole('link', { name: /full record/i }));
    await userEvent.click(await screen.findByRole('button', { name: /clear the record/i }));
    await userEvent.click(await screen.findByRole('button', { name: /clear for good/i }));
    await onDetail();

    await back();

    await waitFor(() => expect(scroller()).not.toBeNull());
  });
});

// The header's Back on these lists has a fixed destination, or does not exist, so it cannot show a
// spent screen left in history. The phone's own back gesture can.
let gestureBack;
const HistoryProbe = () => {
  const navigate = useNavigate();
  gestureBack = () => act(async () => navigate(-1));
  return null;
};

const press = async (name) => userEvent.click(await screen.findByRole('button', { name }));
const leaveList = () => waitFor(() => expect(scroller()).toBeNull());

const deleteOpenItem = async () => {
  await press('Delete');
  await press('Delete for good');
};

describe('finishing a screen returns to the list it was opened from, at the same place', () => {
  it.each([
    ['deleting an item', '/libraries/lib-fiction', async () => {
      await userEvent.click(await screen.findByRole('link', { name: /aurore/i }));
      await deleteOpenItem();
    }],
    // The edit form gives its place in history to the detail screen, which must still know that
    // the list is behind it.
    ['deleting an item just edited from its row', '/libraries/lib-fiction', async () => {
      await editFromRow('Aurore');
      await saveNewTitle();
      await onDetail();
      await deleteOpenItem();
    }],
    ['creating a collection', '/libraries/lib-fiction', async () => {
      await press('Add an item');
      await press('New collection');
      await leaveList();
      await userEvent.type(await screen.findByLabelText(/^name/i), 'Polars');
      await press('Create collection');
    }],
    ['editing a collection', '/libraries/lib-fiction', async () => {
      await press('Actions for the collection Melville');
      await press('Edit');
      await leaveList();
      await press('Save changes');
    }],
    ['creating a library', '/libraries', async () => {
      await press('New library');
      await leaveList();
      await userEvent.type(await screen.findByLabelText(/^name/i), 'Polars');
      await press('Create library');
    }],
    ['editing a library', '/libraries', async () => {
      await press('Actions for Fiction');
      await press('Edit');
      await leaveList();
      await press('Save changes');
    }],
    ['unsharing a library', '/libraries', async () => {
      await press('Actions for Fiction');
      await press('Unshare');
      await leaveList();
      await press(/marie@example.com/);
      await press(/^remove/i);
      await press('Remove for good');
    }],
  ])('after %s', async (_name, list, finish) => {
    renderApp(list, <HistoryProbe />);
    await screen.findAllByRole('button', { name: /^Actions for / });
    scroller().scrollTop = 300;

    await finish();

    await waitFor(() => expect(scroller()).not.toBeNull());
    await screen.findAllByRole('button', { name: /^Actions for / });
    expect(scroller().scrollTop).toBe(300);
    // The list was the first entry, so with nothing left behind it the gesture has nowhere to go.
    await gestureBack();
    expect(scroller()).not.toBeNull();
  });

  // Search is behind the deleted item here, not the library, so the list takes the item's place.
  it('never returns to a deleted item that was opened from search', async () => {
    renderApp(`/search?q=${TERM_MIXED}`, <HistoryProbe />);
    const [actions] = await screen.findAllByRole('button', { name: /^Actions for / });
    await userEvent.click(actions.parentElement.querySelector('a'));
    await deleteOpenItem();
    await waitFor(() => expect(scroller()).not.toBeNull());

    await gestureBack();

    await waitFor(() => expect(header().getByText('Search')).toBeInTheDocument());
  });
});

const openFiction = async () => {
  renderApp('/libraries', <HistoryProbe />);
  await userEvent.click(await screen.findByRole('link', { name: /fiction/i }));
  await screen.findByRole('link', { name: /aurore/i });
};
const onFiction = () => expect(screen.getByRole('link', { name: /aurore/i })).toBeInTheDocument();

// The controls that leave a screen stay live while its write is pending, so the reader can be gone
// before the answer arrives. It must then move nobody.
describe('leaving a screen while its write is still pending', () => {
  let answerWrite;
  beforeEach(() => {
    const answer = globalThis.fetch;
    const held = new Promise((resolve) => {
      answerWrite = () =>
        act(async () => {
          resolve();
          await new Promise((done) => setTimeout(done, 50));
        });
    });
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url, init) => {
        if (['PUT', 'DELETE'].includes(init?.method)) await held;
        return answer(url, init);
      }),
    );
  });

  it('stays on the list when the delete completes after Back', async () => {
    await openFiction();
    await userEvent.click(screen.getByRole('link', { name: /aurore/i }));
    await deleteOpenItem();
    await back();
    await screen.findByRole('link', { name: /aurore/i });

    await answerWrite();

    onFiction();
  });

  it('stays on the list when the save completes after Back', async () => {
    await openFiction();
    await editFromRow('Aurore');
    await saveNewTitle();
    await back();
    await screen.findByRole('link', { name: /aurore/i });

    await answerWrite();

    onFiction();
  });
});

describe('Back to the list restores the reader’s place', () => {
  // The shared stub never intersects, so page two would never load. This one hands the test the
  // trigger. `lib-huge` is the only fixture longer than one page.
  let reachEnd;
  beforeEach(() => {
    vi.stubGlobal(
      'IntersectionObserver',
      class {
        constructor(callback) {
          reachEnd = () => act(async () => callback([{ isIntersecting: true }]));
        }

        observe() {}

        disconnect() {}
      },
    );
  });

  it('reloads as many pages as were open and scrolls back to the same point', async () => {
    renderApp('/libraries/lib-huge');
    await waitFor(() => expect(rows()).toBeGreaterThan(0));
    const onePage = rows();
    await reachEnd();
    await waitFor(() => expect(rows()).toBeGreaterThan(onePage));
    const twoPages = rows();
    scroller().scrollTop = 1700;

    await userEvent.click(document.querySelectorAll('[data-stream-scroller] a[href*="/items/"]')[35]);
    await waitFor(() => expect(scroller()).toBeNull());
    await back();

    await waitFor(() => expect(rows()).toBe(twoPages));
    expect(scroller().scrollTop).toBe(1700);
  });

  it('keeps the place through a failed reload, so that Try again restores it', async () => {
    renderApp('/libraries/lib-huge');
    await waitFor(() => expect(rows()).toBeGreaterThan(0));
    const onePage = rows();
    await reachEnd();
    await waitFor(() => expect(rows()).toBeGreaterThan(onePage));
    const twoPages = rows();
    scroller().scrollTop = 1700;
    await userEvent.click(document.querySelectorAll('[data-stream-scroller] a[href*="/items/"]')[35]);
    await waitFor(() => expect(scroller()).toBeNull());

    const answer = globalThis.fetch;
    let isDown = true;
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url, init) => {
        if (isDown && String(url).includes('nextToken=')) throw new TypeError('Failed to fetch');
        return answer(url, init);
      }),
    );
    await back();
    // Not the read-only notice's own retry, which this unlisted library may also show.
    const alert = await waitFor(() => {
      const found = scroller()?.querySelector('[role="alert"]');
      expect(found).toBeTruthy();
      return found;
    });
    isDown = false;
    await userEvent.click(within(alert).getByRole('button', { name: 'Try again' }));

    await waitFor(() => expect(rows()).toBe(twoPages));
    expect(scroller().scrollTop).toBe(1700);
  });

  // A place belongs to one visit. Opening the library afresh starts at the top, as it always has.
  it('starts at the top when the library is opened again rather than returned to', async () => {
    renderApp('/libraries');
    await userEvent.click(await screen.findByRole('link', { name: /fiction/i }));
    await screen.findByRole('link', { name: /aurore/i });
    scroller().scrollTop = 300;

    await back();
    await userEvent.click(await screen.findByRole('link', { name: /fiction/i }));
    await screen.findByRole('link', { name: /aurore/i });

    expect(scroller().scrollTop).toBe(0);
  });
});
