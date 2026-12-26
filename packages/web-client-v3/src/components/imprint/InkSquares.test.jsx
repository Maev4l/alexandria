import { render } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import InkSquares from './InkSquares.jsx';

describe('InkSquares', () => {
  it('draws three squares', () => {
    const { container } = render(<InkSquares />);
    expect(container.querySelectorAll('[data-mark="ink-squares"] > i')).toHaveLength(3);
  });

  // The words beside the mark are what a screen reader gets: the squares add nothing to say.
  it('is hidden from screen readers and carries no text', () => {
    const { container } = render(<InkSquares />);
    const mark = container.querySelector('[data-mark="ink-squares"]');
    expect(mark).toHaveAttribute('aria-hidden', 'true');
    expect(mark.textContent).toBe('');
  });
});
