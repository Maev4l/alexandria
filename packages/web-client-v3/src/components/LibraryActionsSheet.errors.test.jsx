import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { MemoryRouter } from 'react-router-dom';
import { ApiError, librariesApi } from '@/api';

vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal();
  return {
    ...actual,
    librariesApi: { ...actual.librariesApi, share: vi.fn(), remove: vi.fn() },
  };
});

const LibraryActionsSheet = (await import('./LibraryActionsSheet.jsx')).default;

const library = { id: 'lib1', name: 'Fiction', totalItems: 3, sharedTo: [] };

const renderSheet = () =>
  render(
    <MemoryRouter>
      <LibraryActionsSheet library={library} open onClose={vi.fn()} onChanged={vi.fn()} />
    </MemoryRouter>,
  );

const submitShare = async () => {
  renderSheet();
  await userEvent.click(screen.getByRole('button', { name: 'Share' }));
  const input = screen.getByLabelText(/email/i);
  await userEvent.type(input, 'x@example.com');
  await userEvent.click(screen.getByRole('button', { name: 'Share' }));
  return input;
};

beforeEach(() => vi.resetAllMocks());

describe('share conflicts', () => {
  it.each([
    [404, 'No reader has that email address.'],
    [409, 'This library is already shared with that reader.'],
  ])('puts the %i copy on the email field', async (status, copy) => {
    vi.mocked(librariesApi.share).mockRejectedValue(new ApiError('x', status));
    const input = await submitShare();
    expect(await screen.findByText(copy)).toHaveAttribute('role', 'alert');
    expect(input).toHaveAttribute('aria-invalid', 'true');
  });

  it('clears the field error when the email is edited', async () => {
    vi.mocked(librariesApi.share).mockRejectedValue(new ApiError('x', 409));
    const input = await submitShare();
    await screen.findByText('This library is already shared with that reader.');
    await userEvent.type(input, 'y');
    expect(screen.queryByText('This library is already shared with that reader.')).toBeNull();
    expect(input).not.toHaveAttribute('aria-invalid');
  });

  it('clears the field error when leaving share mode', async () => {
    vi.mocked(librariesApi.share).mockRejectedValue(new ApiError('x', 409));
    await submitShare();
    await screen.findByText('This library is already shared with that reader.');
    await userEvent.click(screen.getByRole('button', { name: 'Back' }));
    await userEvent.click(screen.getByRole('button', { name: 'Share' }));
    expect(screen.queryByText('This library is already shared with that reader.')).toBeNull();
  });

  it('keeps err.message for a 500, in the sheet alert', async () => {
    vi.mocked(librariesApi.share).mockRejectedValue(new ApiError('Boom', 500));
    const input = await submitShare();
    expect(await screen.findByText('Boom')).toHaveAttribute('role', 'alert');
    expect(input).not.toHaveAttribute('aria-invalid');
  });
});

describe('delete', () => {
  const submitDelete = async () => {
    renderSheet();
    await userEvent.click(screen.getByRole('button', { name: 'Delete' }));
    await userEvent.click(screen.getByRole('button', { name: 'Delete for good' }));
  };

  it('says to unshare first on a 409', async () => {
    vi.mocked(librariesApi.remove).mockRejectedValue(new ApiError('x', 409));
    await submitDelete();
    expect(
      await screen.findByText('Unshare this library from every reader before deleting it.'),
    ).toHaveAttribute('role', 'alert');
  });

  it('keeps err.message for a 500', async () => {
    vi.mocked(librariesApi.remove).mockRejectedValue(new ApiError('Boom', 500));
    await submitDelete();
    expect(await screen.findByText('Boom')).toHaveAttribute('role', 'alert');
  });
});
