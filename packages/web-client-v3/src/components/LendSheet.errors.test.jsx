import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError, eventsApi } from '@/api';

vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal();
  return { ...actual, eventsApi: { ...actual.eventsApi, create: vi.fn() } };
});
vi.mock('@/state/ToastContext.jsx', () => ({ useToast: () => ({ confirm: vi.fn() }) }));

const LendSheet = (await import('./LendSheet.jsx')).default;

const submit = async (onLent) => {
  render(
    <LendSheet item={{ id: 'i1', title: 'Dune' }} libraryId="lib1" open onClose={vi.fn()} onLent={onLent} />,
  );
  await userEvent.type(screen.getByLabelText(/who has it/i), 'Marie');
  await userEvent.click(screen.getByRole('button', { name: 'Record the loan' }));
};

beforeEach(() => vi.resetAllMocks());

describe('lending an item', () => {
  it('says the item changed and re-reads it on a 409', async () => {
    vi.mocked(eventsApi.create).mockRejectedValue(new ApiError('x', 409));
    const onLent = vi.fn();
    await submit(onLent);
    expect(await screen.findByText('This item changed since you opened it.')).toHaveAttribute(
      'role',
      'alert',
    );
    expect(onLent).toHaveBeenCalledTimes(1);
  });

  it('keeps err.message for a 500 and does not re-read', async () => {
    vi.mocked(eventsApi.create).mockRejectedValue(new ApiError('Boom', 500));
    const onLent = vi.fn();
    await submit(onLent);
    expect(await screen.findByText('Boom')).toHaveAttribute('role', 'alert');
    expect(onLent).not.toHaveBeenCalled();
  });
});
