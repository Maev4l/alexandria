import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError, eventsApi } from '@/api';

vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal();
  return { ...actual, eventsApi: { ...actual.eventsApi, create: vi.fn() } };
});
vi.mock('@/state/ToastContext.jsx', () => ({ useToast: () => ({ confirm: vi.fn() }) }));

const ItemActionsSheet = (await import('./ItemActionsSheet.jsx')).default;

const renderSheet = (item, onChanged) =>
  render(
    <MemoryRouter>
      <ItemActionsSheet item={item} libraryId="lib1" open onClose={vi.fn()} onChanged={onChanged} />
    </MemoryRouter>,
  );

beforeEach(() => vi.resetAllMocks());

describe('item actions menu conflicts', () => {
  it('says the item changed and re-reads it when Mark returned hits a 409', async () => {
    vi.mocked(eventsApi.create).mockRejectedValue(new ApiError('x', 409));
    const onChanged = vi.fn();
    renderSheet({ id: 'i1', title: 'Dune', lentTo: 'Marie' }, onChanged);
    await userEvent.click(screen.getByRole('button', { name: /mark returned/i }));
    expect(await screen.findByText('This item changed since you opened it.')).toHaveAttribute(
      'role',
      'alert',
    );
    expect(onChanged).toHaveBeenCalledTimes(1);
  });

  it('says the item changed and re-reads it when Lend hits a 409', async () => {
    vi.mocked(eventsApi.create).mockRejectedValue(new ApiError('x', 409));
    const onChanged = vi.fn();
    renderSheet({ id: 'i1', title: 'Dune' }, onChanged);
    await userEvent.click(screen.getByRole('button', { name: /^lend$/i }));
    await userEvent.type(screen.getByLabelText(/who has it/i), 'Marie');
    await userEvent.click(screen.getByRole('button', { name: /record the loan/i }));
    expect(await screen.findByText('This item changed since you opened it.')).toHaveAttribute(
      'role',
      'alert',
    );
    expect(onChanged).toHaveBeenCalledTimes(1);
  });
});
