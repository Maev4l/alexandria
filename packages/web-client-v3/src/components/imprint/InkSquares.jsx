// The waiting mark of a book lookup: three squares inked one after the other, then all cleared.
// It only ever follows words that already say what is happening, so it is hidden from screen
// readers and holds no text.
//
// THE BASE STYLE IS INKED, and the animation only takes the ink away. The reduced-motion rule in
// index.css runs every animation once in 0ms, after which the element falls back to this base:
// three still, inked squares rather than three empty ones.
//
// `currentColor` for both rule and ground, so the mark takes the ink of whatever it sits in (the
// camera caption, a disabled button) without knowing which.
const SQUARE = 'size-2 border border-current bg-current';

const InkSquares = () => (
  <span data-mark="ink-squares" aria-hidden="true" className="ml-2 inline-flex gap-1">
    <i className={`${SQUARE} animate-[ink-first_1600ms_step-end_infinite]`} />
    <i className={`${SQUARE} animate-[ink-second_1600ms_step-end_infinite]`} />
    <i className={`${SQUARE} animate-[ink-third_1600ms_step-end_infinite]`} />
  </span>
);

export default InkSquares;
