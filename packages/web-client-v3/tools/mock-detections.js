// Fixture responses for POST /detections (openapi.yaml: DetectRequest / DetectResponse).
//
// This route decides which states of the capture flow are even reachable to build and screenshot
// (ui-v3.md, ruling G): a mock that only ever returns one clean answer would leave the unknown
// code, the failed lookup and the manual-entry fallback completely unbuilt, because nobody can
// design or critique a state they cannot reach. So this file is deliberately keyed off a fixed,
// documented input per state (an ISBN, a title, or a sentinel string standing in for an image)
// rather than random or synthetic data - a state reachable only by chance cannot be screenshot
// twice.
//
// BOOKS: an ISBN lookup answers with one book, an empty list for a code the sources do not know,
// or a 502 when they did not answer. A book carries `id`, `title`, `authors`, `summary` (`''`
// when unknown), `isbn`, `source` (diagnosis only, never shown) and `pictureUrl`, which is left
// out when there is no cover.
//
// FILMS: shapes are cross-checked against the real handler
// (packages/functions/api/handlers/detection.go, models.go, internal/domain/entities.go,
// services/resolvers/tmdb.go), not just the OpenAPI doc, because the Go struct tags matter here
// in ways the doc alone does not capture:
//   - `DetectResponse.DetectedVideos` is `[]T` with `omitempty` - and Go's `encoding/json` omits
//     a slice whenever it has zero length, WHETHER OR NOT it is nil.
//   - `ExtractedTitle *string` with `omitempty` only omits on a NIL pointer - a non-nil pointer
//     to "" is still emitted. But OCR failing to read anything legible never reaches a
//     non-nil-empty-string state on the real backend, so that is not a shape this file models.
//   - `Directors`/`Cast` have NO `omitempty` on DetectedVideoResponse, but the zero value of a Go
//     slice is `nil`, which still marshals to JSON `null` - so TMDB's failure candidate
//     serializes with `"directors":null`, not `[]`. `ReleaseYear`/`Duration`/`TmdbId` are plain
//     non-pointer, non-omitempty fields, so it still carries `0`, `0` and `""`.
//   - `PictureUrl *string` and `Error *string` carry `omitempty`: a nil pointer is ABSENT on the
//     wire, never an explicit `null`. TMDB leaves `PictureUrl` nil when there is no poster.
// The client must read absence, never an empty-array check: `omitempty` fields arrive absent on
// the wire, not null, so a presence check is the only correct test.
//
// For films, "no usable result" is NOT "zero candidates": TMDB emits one candidate carrying
// `error` on zero matches (services/resolvers/tmdb.go). The fully-empty response is kept as its
// own case: the schema permits an absent array and a client must survive it, but it corresponds
// to the TMDB access token being unset, not to "no film matches this title".

const cover = (n) => `/mock-thumbnails/cover-${n}.webp`;

// The source names the API puts in `source`, and TMDB's for films.
const BNF_AND_GOOGLE = 'BnF, Google';
const GOOGLE = 'Google';
const TMDB = 'TMDB';

// ---------------------------------------------------------------------------------------------
// Books (type: 0, keyed by `code`)
// ---------------------------------------------------------------------------------------------

// A complete book, with a summary long enough to be cut on the results screen. Real, valid
// ISBN-13s here and below, so a barcode-format check downstream never rejects them.
export const ISBN_FOUND = '9782070408504';

// A long title holding one unbroken word, and several authors: together they are taller than the
// cover, and the word is wider than the column unless it is allowed to break.
export const ISBN_LONG = '9782070368228';

// No summary and no cover: the screen must hold its shape with neither.
export const ISBN_BARE = '9791026823384';

// A code no source knows.
export const ISBN_NOT_FOUND = '9781000000000';

// The sources did not answer.
export const ISBN_SOURCES_DOWN = '9999999999999';

const BOOKS = {
  [ISBN_FOUND]: {
    title: 'Le Petit Prince',
    authors: ['Antoine de Saint-Exupéry'],
    summary:
      'Un aviateur, tombé en panne dans le désert du Sahara à mille milles de toute région ' +
      'habitée, est réveillé au lever du jour par une petite voix qui lui demande de dessiner ' +
      'un mouton. Celui qui parle est un petit prince venu d’une planète à peine plus grande ' +
      'qu’une maison, où il a laissé trois volcans et une rose orgueilleuse qu’il ne savait ' +
      'pas aimer. Avant d’arriver sur la Terre, il a visité d’autres mondes, habités chacun ' +
      'par une grande personne très occupée : un roi sans sujets, un vaniteux, un buveur, un ' +
      'businessman qui compte les étoiles, un allumeur de réverbères et un géographe qui n’a ' +
      'jamais rien vu. Sur la Terre, il rencontre un serpent, un jardin plein de roses et un ' +
      'renard qui lui apprend ce que veut dire apprivoiser. Huit jours après la panne, ' +
      'l’eau vient à manquer, et il faut partir à la recherche d’un puits.',
    pictureUrl: cover(2),
    source: BNF_AND_GOOGLE,
  },
  [ISBN_LONG]: {
    title: 'Anticonstitutionnellementiques : chroniques d’une république à la dérive et de ses héritiers',
    authors: [
      'Brian Wood',
      'Riccardo Burchielli',
      'Kristian Donaldson',
      'Nathan Fox',
      'Danijel Žeželj',
    ],
    summary: 'Un jeune reporter découvre une ville devenue une zone de guerre.',
    pictureUrl: cover(4),
    source: BNF_AND_GOOGLE,
  },
  [ISBN_BARE]: {
    title: 'Le zoo',
    authors: ['Scott Snyder', 'Nick Dragotta'],
    summary: '',
    source: 'BnF',
  },
};

const detectBook = (code) => {
  if (!code) return { status: 400, body: { message: 'code is required for book detection' } };

  if (code === ISBN_SOURCES_DOWN) {
    return {
      status: 502,
      body: { message: 'The book sources did not answer. Try again in a moment.' },
    };
  }

  if (code === ISBN_NOT_FOUND) return { status: 200, body: { detectedBooks: [] } };

  // Any other code: one clean match, for exploratory dev use while building screens that do not
  // care which state they are looking at. The constants above are what actually reach the states
  // this route exists to serve - do not screenshot a documented state off this branch.
  const book = BOOKS[code] ?? {
    title: 'Ouvrage sans particularité',
    authors: ['Anonyme'],
    summary: 'Résultat de secours pour un code non répertorié dans les fixtures.',
    pictureUrl: cover(1),
    source: GOOGLE,
  };

  return { status: 200, body: { detectedBooks: [{ id: code, ...book, isbn: code }] } };
};

// ---------------------------------------------------------------------------------------------
// Videos (type: 1, keyed by `title` for a typed search, or by `image` for an OCR capture)
// ---------------------------------------------------------------------------------------------

// Several candidates, most with artwork and one without, reached through the typed-title path.
export const TITLE_MIXED_ARTWORK = 'Les Tontons flingueurs';

// THE RESOLVER'S OWN MAXIMUM, five candidates. Measured rather than assumed: `tmdb.go:161` slices
// the deduped `fr-FR` + `en-US` results to `maxResults := 5` before fetching any details, so five
// is the most this screen can ever show for a film — and the cap is OURS, not TMDB's. The search
// request asks for no limit at all and TMDB returns a full page of 20; a line in our resolver is
// what a visual ruling now depends on, which is exactly why this fixture exists rather than a
// note saying "probably three".
//
// It exists because nothing in either suite had ever rendered more than three candidates, so
// "what do five primary plates look like stacked" was a question nobody could answer by looking.
// A design ruling defended on a count nobody has seen is the substrate problem in its purest
// form.
export const TITLE_FIVE_CANDIDATES = 'Le Samouraï';

// A response with NO candidates at all. Video detection queries only TMDB
// (services/lookup_video.go), and TMDB never returns an empty array on a real content miss (see
// TITLE_TRUE_MISS below) - the only way this shape occurs is `getTmdbAccessToken()` failing or
// returning an empty token (tmdb.go:122-133, both branches `ch <- nil`, contributing nothing at
// all, not even an error candidate). That is a configuration failure, not "no film matches this
// title", and is kept here as its own case because the schema allows an absent array and a
// client must survive it.
export const TITLE_NO_RESULT = 'Film Introuvable XYZ';

// The TRUE full miss for a typed title: TMDB always emits exactly one candidate carrying `error`
// on zero matches (tmdb.go:150-158), so `detectedVideos` has length 1, not 0. This is
// simultaneously Finding 1 (a video candidate can and does carry `error`) and Finding 2 (this,
// not an empty array, is what a real video miss looks like) - because video has only one
// resolver, its failure IS the full-miss shape; there is no second resolver left to check.
export const TITLE_TRUE_MISS = 'Film Sans Correspondance TMDB';

// The request itself fails, reached through a typed title (no image/OCR involved).
export const TITLE_NETWORK_ERROR = 'TRIGGER_NETWORK_ERROR';

// OCR read the cover as a plausible-but-wrong title, and the search on that wrong text finds a
// real, confident, WRONG match - not an empty result and not an errored one. This is the
// dangerous case editability exists for: a miss at least signals something is off, but a wrong
// match that looks legitimate is the one a reader could accept without noticing.
// `extractedTitle` comes back as "Le Trou" (a different, real Jacques Becker film) as if OCR
// mistook a worn/glare-hit cover.
export const IMAGE_OCR_MISREAD = 'fixture:ocr-misread-cover';

// OCR read SOME text, but it matches nothing on TMDB - the OCR-path counterpart of
// TITLE_TRUE_MISS, and built the same way: one TMDB candidate carrying `error`, plus
// `extractedTitle` set to the (legible but wrong-enough-to-match-nothing) text OCR produced.
export const IMAGE_OCR_TRUE_MISS = 'fixture:ocr-tmdb-no-match';

// OCR produced NO legible text at all (glare, motion blur). On the real backend
// (handlers/detection.go's `if extracted == "" { ... early return ... }`) this returns before
// `extractedTitle` is ever assigned, so the response is `DetectResponse{DetectedVideos: []}` -
// which `omitempty` then drops entirely, same as every other empty-array case in this file.
// Round 1 of this fixture modelled this state as `extractedTitle: ''` (present, empty) - that
// shape does not exist on the real backend; `extractedTitle` is only ever set inside the
// non-empty branch, so a fully illegible cover produces `{}`, identical on the wire to
// TITLE_NO_RESULT. Kept as its own named constant anyway because it is reached through a
// different INPUT (an image, not a title) and a capture screen needs to exercise that path
// specifically, even though the two responses are byte-identical.
export const IMAGE_OCR_NO_RESULT = 'fixture:ocr-illegible-cover';

// The OCR call itself fails (Bedrock/Claude vision unreachable, etc). Reached through the
// image/OCR path specifically, so a capture screen's error handling is exercised on both of its
// inputs, not just the typed-title one. Message copied verbatim from
// handlers/detection.go's `ExtractTextFromImage` error branch.
export const IMAGE_OCR_NETWORK_ERROR = 'fixture:ocr-network-error';

const detectVideoFromTitle = (title) => {
  if (title === TITLE_NETWORK_ERROR) {
    return { status: 500, body: { message: 'Detection service unavailable' } };
  }

  if (title === TITLE_NO_RESULT) {
    return { status: 200, body: {} };
  }

  if (title === TITLE_TRUE_MISS) {
    return {
      status: 200,
      body: {
        detectedVideos: [
          // Copied field-for-field from tmdb.go:150-158's zero-value literal: every field not
          // explicitly set keeps Go's zero value - `null` for nil slices (`directors`/`cast`),
          // `0` for `releaseYear`/`duration`, `''` for `tmdbId` (none of these are pointers with
          // `omitempty` on DetectedVideoResponse, so none of them are simply absent).
          {
            id: '',
            title: '',
            summary: '',
            directors: null,
            cast: null,
            releaseYear: 0,
            duration: 0,
            tmdbId: '',
            source: TMDB,
            error: `No movies found for title: ${title}`,
          },
        ],
      },
    };
  }

  if (title === TITLE_FIVE_CANDIDATES) {
    // Exactly `tmdb.go:161`'s `maxResults := 5` — the most this screen can ever hold for a film,
    // and the state the primary-plate ruling has to survive being looked at.
    //
    // FIVE DIFFERENT FILMS, not five editions of one, and the first draft of this fixture got it
    // wrong. `search/movie?query=` matches TITLES and returns distinct movies; editions of a
    // single work are the BOOK side's shape, because an ISBN identifies one edition and Google
    // may hold several volume records against it. Rendered, the mistake was obvious and would
    // have been invisible in the source: five rows carrying the identical director, year, runtime
    // and cast, differing only by a suffix I had invented. That misrepresents both what the
    // reader is choosing between and how hard the choice is.
    return {
      status: 200,
      body: {
        detectedVideos: [
          {
            id: 'tmdb-samourai-1967',
            title: 'Le Samouraï',
            summary: 'Jef Costello, tueur à gages, prépare son alibi.',
            pictureUrl: cover(5),
            directors: ['Jean-Pierre Melville'],
            cast: ['Alain Delon', 'François Périer', 'Nathalie Delon'],
            releaseYear: 1967,
            duration: 105,
            tmdbId: '10366',
            source: TMDB,
          },
          {
            id: 'tmdb-samourai-1945',
            title: 'The Last Samurai',
            summary: 'Un capitaine américain formé par un chef samouraï.',
            pictureUrl: cover(6),
            directors: ['Edward Zwick'],
            cast: ['Tom Cruise', 'Ken Watanabe', 'Billy Connolly'],
            releaseYear: 2003,
            duration: 154,
            tmdbId: '616',
            source: TMDB,
          },
          // No poster ingested for this entry — the empty frame exercised inside a long list
          // rather than only in the three-candidate case.
          {
            id: 'tmdb-samourai-doc',
            title: 'Melville, le dernier samouraï',
            summary: 'Portrait documentaire du cinéaste.',
            directors: ['Olivier Bohler'],
            cast: ['Jean-Pierre Melville'],
            releaseYear: 2015,
            duration: 62,
            tmdbId: '387412',
            source: TMDB,
          },
          {
            id: 'tmdb-samourai-7',
            title: 'Les Sept Samouraïs',
            summary: 'Un village de paysans engage sept rōnin pour le défendre.',
            pictureUrl: cover(1),
            directors: ['Akira Kurosawa'],
            cast: ['Toshirō Mifune', 'Takashi Shimura', 'Keiko Tsushima'],
            releaseYear: 1954,
            duration: 207,
            tmdbId: '346',
            source: TMDB,
          },
          {
            id: 'tmdb-samourai-ghost',
            title: 'Ghost Dog : la voie du samouraï',
            summary: 'Un tueur à gages vit selon le code du bushido.',
            pictureUrl: cover(3),
            directors: ['Jim Jarmusch'],
            cast: ['Forest Whitaker', 'John Tormey', 'Cliff Gorman'],
            releaseYear: 1999,
            duration: 116,
            tmdbId: '9464',
            source: TMDB,
          },
        ],
      },
    };
  }

  if (title === TITLE_MIXED_ARTWORK) {
    return {
      status: 200,
      body: {
        detectedVideos: [
          {
            id: 'tmdb-tontons-1',
            title: 'Les Tontons flingueurs',
            summary: 'Le parrain Fernand Naudin doit régler les affaires de son défunt ami.',
            pictureUrl: cover(5),
            directors: ['Georges Lautner'],
            cast: ['Lino Ventura', 'Bernard Blier', 'Francis Blanche'],
            releaseYear: 1963,
            duration: 105,
            tmdbId: '31435',
            source: TMDB,
            // `error` omitted, not `null` - see the file header's note on `omitempty`.
          },
          // A LONG TITLE, deliberately: with nothing long enough to wrap, an assertion that the
          // title is not truncated could pass without ever exercising a wrap. TMDB genuinely returns
          // sub-titled release variants like this.
          {
            id: 'tmdb-tontons-2',
            title: 'Les Tontons flingueurs — version restaurée 4K, édition collector du 60e anniversaire',
            summary: 'Édition remasterisée.',
            pictureUrl: cover(6),
            directors: ['Georges Lautner'],
            cast: ['Lino Ventura', 'Bernard Blier'],
            releaseYear: 1963,
            duration: 105,
            tmdbId: '31436',
            source: TMDB,
          },
          // TMDB has the record but no poster ingested for this particular entry - the video-side
          // exception to "artwork present is the normal case". `pictureUrl` omitted, not `null`:
          // TMDB leaves its pointer nil, and `omitempty` drops it.
          {
            id: 'tmdb-tontons-3',
            title: 'Les Tontons flingueurs',
            summary: 'Fiche sans affiche référencée.',
            directors: ['Georges Lautner'],
            cast: [],
            releaseYear: 1963,
            duration: 105,
            tmdbId: '31437',
            source: TMDB,
          },
        ],
      },
    };
  }

  // Any other title: one clean match, for exploratory dev use - see the book-side default.
  return {
    status: 200,
    body: {
      detectedVideos: [
        {
          id: 'tmdb-default',
          title: title || 'Film sans particularité',
          summary: 'Résultat de secours pour un titre non répertorié dans les fixtures.',
          pictureUrl: cover(2),
          directors: ['Anonyme'],
          cast: [],
          releaseYear: 2000,
          duration: 100,
          tmdbId: '1',
          source: TMDB,
        },
      ],
    },
  };
};

const detectVideoFromImage = (image) => {
  if (image === IMAGE_OCR_NETWORK_ERROR) {
    return { status: 500, body: { message: 'Failed to extract text from image' } };
  }

  if (image === IMAGE_OCR_NO_RESULT) {
    // See the constant's own comment: the real backend returns before ever setting
    // `extractedTitle` on this path, so this is genuinely `{}` - not `extractedTitle: ''`.
    return { status: 200, body: {} };
  }

  if (image === IMAGE_OCR_TRUE_MISS) {
    const extractedTitle = 'Xyzzy Fnord 1987';
    return {
      status: 200,
      body: {
        extractedTitle,
        detectedVideos: [
          {
            id: '',
            title: '',
            summary: '',
            directors: null,
            cast: null,
            releaseYear: 0,
            duration: 0,
            tmdbId: '',
            source: TMDB,
            error: `No movies found for title: ${extractedTitle}`,
          },
        ],
      },
    };
  }

  if (image === IMAGE_OCR_MISREAD) {
    return {
      status: 200,
      body: {
        extractedTitle: 'Le Trou',
        detectedVideos: [
          {
            id: 'tmdb-le-trou',
            title: 'Le Trou',
            summary: 'Quatre détenus préparent leur évasion de la Santé.',
            pictureUrl: cover(4),
            directors: ['Jacques Becker'],
            cast: ['Michel Constantin', 'Jean Keraudy'],
            releaseYear: 1960,
            duration: 132,
            tmdbId: '48434',
            source: TMDB,
          },
        ],
      },
    };
  }

  // Any other image payload: OCR reads it correctly and TMDB finds one clean match - the
  // exploratory/default branch, mirroring the two title-keyed defaults above.
  return {
    status: 200,
    body: {
      extractedTitle: 'Inception',
      detectedVideos: [
        {
          id: 'tmdb-inception',
          title: 'Inception',
          summary: "Un voleur s'infiltre dans les rêves pour y implanter une idée.",
          pictureUrl: cover(1),
          directors: ['Christopher Nolan'],
          cast: ['Leonardo DiCaprio', 'Joseph Gordon-Levitt'],
          releaseYear: 2010,
          duration: 148,
          tmdbId: '27205',
          source: TMDB,
        },
      ],
    },
  };
};

const detectVideo = (image, title) => {
  // Priority order copied from handlers/detection.go's `handleVideoDetection`: "Priority: manual
  // title > OCR from image" - a non-empty `title` is used even when an `image` is ALSO present,
  // and OCR only runs in the `else if` branch when there is no usable title. Fix round 1 of this
  // fixture had this backwards (image checked first), which would have quietly made a
  // simultaneously-supplied title unreachable in a client that (matching the real API) sends
  // whichever one it collected - the opposite of what the backend actually does.
  if (title) return detectVideoFromTitle(title);
  if (image) return detectVideoFromImage(image);
  return {
    status: 400,
    body: { message: "Video detection requires either 'image' (base64) or 'title' field" },
  };
};

// Entry point wired into tools/mock-api.js for `POST /detections`.
export const handleDetection = (body) => {
  const { type, code, image, title } = body ?? {};

  if (type === 0) return detectBook(code);
  if (type === 1) return detectVideo(image, title);

  return { status: 400, body: { message: 'type must be 0 (book) or 1 (video)' } };
};
