import { describe, expect, it } from 'vitest';
import { handleMockRequest } from '../../tools/mock-api.js';
import {
  IMAGE_OCR_MISREAD,
  IMAGE_OCR_NETWORK_ERROR,
  IMAGE_OCR_NO_RESULT,
  IMAGE_OCR_TRUE_MISS,
  ISBN_BARE,
  ISBN_FOUND,
  ISBN_LONG,
  ISBN_NOT_FOUND,
  ISBN_SOURCES_DOWN,
  TITLE_FIVE_CANDIDATES,
  TITLE_MIXED_ARTWORK,
  TITLE_NETWORK_ERROR,
  TITLE_NO_RESULT,
  TITLE_TRUE_MISS,
} from '../../tools/mock-detections.js';

// Exercises the route through handleMockRequest (as the real HTTP layer calls it), not by
// importing detectBook/detectVideo directly - the point of this suite is that `POST /detections`
// with these exact, documented bodies reaches these exact states, which is what a capture screen
// will actually send.
const detect = (body) => handleMockRequest('POST', '/api/v1/detections', body);

describe('handleMockRequest - POST /detections', () => {
  describe('books (type 0)', () => {
    const book = (code) => {
      const res = detect({ type: 0, code });
      expect(res.status).toBe(200);
      expect(res.body.detectedBooks).toHaveLength(1);
      // The API's book answer carries no `error` key at all.
      expect(res.body.detectedBooks[0]).not.toHaveProperty('error');
      expect(res.body.detectedBooks[0].isbn).toBe(code);
      return res.body.detectedBooks[0];
    };

    it('serves a complete book, with a summary long enough to be cut on screen', () => {
      const found = book(ISBN_FOUND);
      expect(ISBN_FOUND).toBe('9782070408504');
      expect(found.title).toBe('Le Petit Prince');
      expect(found.authors).toHaveLength(1);
      expect(found.pictureUrl).toBeTruthy();
      expect(found.summary.length).toBeGreaterThanOrEqual(700);
      expect(found.source).toBe('BnF, Google');
    });

    it('serves a long title with an unbroken word, five authors and a one-sentence summary', () => {
      const long = book(ISBN_LONG);
      expect(ISBN_LONG).toBe('9782070368228');
      const bytes = new TextEncoder().encode(long.title).length;
      expect(bytes).toBeGreaterThanOrEqual(90);
      expect(bytes).toBeLessThanOrEqual(100);
      expect(long.title.split(/\s/).some((word) => /^\p{L}{30}$/u.test(word))).toBe(true);
      expect(long.authors).toHaveLength(5);
      expect(long.pictureUrl).toBeTruthy();
      expect(long.summary.match(/[.!?]/g)).toHaveLength(1);
    });

    it('serves a book with no summary and no cover', () => {
      const bare = book(ISBN_BARE);
      expect(ISBN_BARE).toBe('9791026823384');
      expect(bare.title).toBe('Le zoo');
      expect(bare.authors).toHaveLength(2);
      expect(bare.summary).toBe('');
      // Absent, not empty: the API leaves the key out when there is no cover.
      expect(bare).not.toHaveProperty('pictureUrl');
    });

    it('answers an unknown ISBN with an empty list', () => {
      expect(ISBN_NOT_FOUND).toBe('9781000000000');
      const res = detect({ type: 0, code: ISBN_NOT_FOUND });
      expect(res.status).toBe(200);
      expect(res.body).toEqual({ detectedBooks: [] });
    });

    it('answers 502 with a message when the sources did not answer', () => {
      expect(ISBN_SOURCES_DOWN).toBe('9999999999999');
      const res = detect({ type: 0, code: ISBN_SOURCES_DOWN });
      expect(res.status).toBe(502);
      expect(res.body).toEqual({
        message: 'The book sources did not answer. Try again in a moment.',
      });
    });

    it('400s a book detection request with no code', () => {
      const res = detect({ type: 0 });
      expect(res.status).toBe(400);
    });

    it('serves one clean book for any other code', () => {
      expect(book('1234567890123').title).toBeTruthy();
    });
  });

  describe('videos (type 1) - typed title search', () => {
    it('serves several candidates, most with artwork and one without', () => {
      const res = detect({ type: 1, title: TITLE_MIXED_ARTWORK });
      expect(res.status).toBe(200);
      expect(res.body.detectedVideos).toHaveLength(3);
      const withoutCover = res.body.detectedVideos.filter((c) => !c.pictureUrl);
      expect(withoutCover).toHaveLength(1);
      // Same rule as the book-side test above: TMDB's no-artwork candidate must be ABSENT, not
      // present-as-`null` (file header, fix round 2).
      expect(withoutCover[0]).not.toHaveProperty('pictureUrl');
      expect(res.body.detectedVideos.every((c) => !('error' in c))).toBe(true);
      // No OCR ran on a typed search, so the field the OCR path populates must be absent
      // entirely - not null, per the presence-over-value rule this whole route is built to.
      expect(res.body.extractedTitle).toBeUndefined();
    });

    // Finding 1 + Finding 2 together: video has exactly one resolver (TMDB), and TMDB always
    // emits one errored candidate on zero matches (tmdb.go:150-158) - so this single case is
    // simultaneously "a video candidate can carry error" and "the true video miss shape".
    it('produces a length-1 array of one errored TMDB candidate on a true miss, not an empty array', () => {
      const res = detect({ type: 1, title: TITLE_TRUE_MISS });
      expect(res.status).toBe(200);
      expect(res.body.detectedVideos).toHaveLength(1);
      expect(res.body.detectedVideos[0]).toMatchObject({ source: 'TMDB', title: '' });
      expect(res.body.detectedVideos[0].error).toContain(TITLE_TRUE_MISS);
      expect(res.body.extractedTitle).toBeUndefined();
    });

    it('serves a genuinely empty response only for the TMDB-misconfigured case, distinct from a true miss', () => {
      const res = detect({ type: 1, title: TITLE_NO_RESULT });
      expect(res.status).toBe(200);
      expect(res.body.detectedVideos).toBeUndefined();
      expect(res.body.extractedTitle).toBeUndefined();
    });

    it('fails the request itself on a network/server error', () => {
      const res = detect({ type: 1, title: TITLE_NETWORK_ERROR });
      expect(res.status).toBe(500);
      expect(res.body.detectedVideos).toBeUndefined();
    });

    it('400s a video detection request with neither image nor title', () => {
      const res = detect({ type: 1 });
      expect(res.status).toBe(400);
    });
    // The resolver's own maximum, measured rather than assumed: `tmdb.go:161` slices the deduped
    // fr-FR + en-US results to five before fetching any details, so five is the most this screen
    // can ever show for a film. The cap is OURS — the search request asks for no limit and TMDB
    // returns a full page of 20 — which is why a fixture pins it rather than a note guessing.
    it('serves the resolver\'s maximum of five candidates, as five DIFFERENT films', () => {
      const res = detect({ type: 1, title: TITLE_FIVE_CANDIDATES });
      expect(res.status).toBe(200);
      expect(res.body.detectedVideos).toHaveLength(5);
      // Different films, not editions of one. `search/movie?query=` matches TITLES; editions of a
      // single work are the BOOK side's shape, because an ISBN identifies one edition and Google
      // may hold several volume records against it. The first draft of this fixture had five
      // editions of one film — invisible in the source, obvious the moment it was rendered as
      // five rows carrying an identical director, year, runtime and cast.
      const titles = new Set(res.body.detectedVideos.map((c) => c.title));
      const directors = new Set(res.body.detectedVideos.map((c) => c.directors[0]));
      const years = new Set(res.body.detectedVideos.map((c) => c.releaseYear));
      expect(titles.size).toBe(5);
      expect(directors.size).toBe(5);
      expect(years.size).toBe(5);
      // One without a poster, so the empty frame is exercised inside a long list too.
      expect(res.body.detectedVideos.filter((c) => !c.pictureUrl)).toHaveLength(1);
      expect(res.body.detectedVideos.every((c) => !('error' in c))).toBe(true);
    });
  });

  describe('videos (type 1) - OCR capture', () => {
    it('extracts a plausible-but-wrong title and returns a confident, wrong match for it', () => {
      const res = detect({ type: 1, image: IMAGE_OCR_MISREAD });
      expect(res.status).toBe(200);
      // The whole reason `extractedTitle` is editable: this is a real, well-formed title - just
      // not the one on the cover the reader is holding.
      expect(res.body.extractedTitle).toBe('Le Trou');
      expect(res.body.detectedVideos).toHaveLength(1);
      expect(res.body.detectedVideos[0].title).toBe('Le Trou');
      // `error` on a matched candidate must be ABSENT, not `null` (file header, fix round 2).
      expect(res.body.detectedVideos[0]).not.toHaveProperty('error');
    });

    // The OCR-path counterpart of TITLE_TRUE_MISS: OCR read something, but TMDB has no match
    // for it - one errored candidate, plus the (legible) text OCR actually produced.
    it('extracts legible text that matches nothing on TMDB, and surfaces the errored candidate', () => {
      const res = detect({ type: 1, image: IMAGE_OCR_TRUE_MISS });
      expect(res.status).toBe(200);
      expect(res.body.extractedTitle).toBe('Xyzzy Fnord 1987');
      expect(res.body.detectedVideos).toHaveLength(1);
      expect(res.body.detectedVideos[0].error).toContain('Xyzzy Fnord 1987');
    });

    // Fix round 2 drive-by correction: round 1 modelled "OCR found nothing legible" as
    // `extractedTitle: ''` (present, empty). The real backend (handlers/detection.go) returns
    // BEFORE ever assigning `extractedTitle` on this path, so the true shape is `{}` - byte
    // identical to a typed search's no-result case, just reached via a different input.
    it('serves a fully empty response when OCR reads nothing legible at all', () => {
      const res = detect({ type: 1, image: IMAGE_OCR_NO_RESULT });
      expect(res.status).toBe(200);
      expect(res.body.extractedTitle).toBeUndefined();
      expect(res.body.detectedVideos).toBeUndefined();
    });

    it('fails the request itself on a network/server error, reached via the image input', () => {
      const res = detect({ type: 1, image: IMAGE_OCR_NETWORK_ERROR });
      expect(res.status).toBe(500);
      expect(res.body.message).toBe('Failed to extract text from image');
    });

    // Fix round 2 drive-by correction: handlers/detection.go's real precedence is "manual title
    // > OCR from image" - round 1 had this backwards. A title is used whenever present and
    // non-empty, even if an image was also supplied; OCR only runs when there is no usable title.
    it('prefers a simultaneously-supplied title over the image, matching the real backend precedence', () => {
      const res = detect({ type: 1, image: IMAGE_OCR_MISREAD, title: TITLE_MIXED_ARTWORK });
      expect(res.body.extractedTitle).toBeUndefined();
      expect(res.body.detectedVideos).toHaveLength(3);
    });
  });

  it('400s an unsupported detection type', () => {
    const res = detect({ type: 2, code: '9780000000000' });
    expect(res.status).toBe(400);
  });

  it('is reachable through handleMockRequest at the versioned API path', () => {
    // Guards the wiring in tools/mock-api.js itself, not just the fixture module in isolation.
    const res = handleMockRequest('POST', '/api/v1/detections', {
      type: 0,
      code: ISBN_FOUND,
    });
    expect(res.status).toBe(200);
    expect(res.body.detectedBooks.length).toBeGreaterThan(0);
  });
});
