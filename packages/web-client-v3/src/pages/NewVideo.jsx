import { useEffect, useState } from 'react';
import { useLocation, useNavigate, useParams } from 'react-router-dom';
import AppHeader from '@/components/AppHeader.jsx';
import ItemForm from '@/components/ItemForm.jsx';
import { collectionsApi, itemsApi } from '@/api';
import { seedFromAddFlowState } from '@/lib/addFlowState.js';
import { useLeaveFor } from '@/lib/useLeaveFor.js';

const FILM = 1;

// Manual entry, reached either from AddVideo's own "Enter by hand" escape or as the fallback
// when cover-OCR + TMDB search finds nothing (see AddVideo). No item exists yet, so `initial`
// starts from whatever the previous screen already knew — the query string, `?collectionId=` —
// the same seeding NewBook does for the identical reason: state is gone on a cold load, which
// is exactly when the loss would be silent.
const NewVideo = () => {
  const { libraryId } = useParams();
  const navigate = useNavigate();
  const leaveFor = useLeaveFor();
  const location = useLocation();
  const [collections, setCollections] = useState([]);

  useEffect(() => {
    let cancelled = false;
    // Best-effort: a collection picker with no options is a smaller loss than blocking a
    // reader who came here to add a film from ever seeing the form.
    collectionsApi
      .list(libraryId)
      .then((response) => {
        if (!cancelled) setCollections(response?.collections ?? []);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [libraryId]);

  const onSubmit = async (payload) => {
    const created = await itemsApi.createVideo(libraryId, payload);
    // Left in history, the submitted form would invite filing the same item twice.
    leaveFor(`/libraries/${libraryId}/items/${created.id}`);
  };

  return (
    <div className="flex h-dvh flex-col bg-paper">
      <AppHeader title="New film" onBack={() => navigate(-1)} search={false} />
      <main
        data-scroll-region
        className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-4 pb-[max(1rem,env(safe-area-inset-bottom))]"
      >
        <h1 className="sr-only">New film</h1>
        <ItemForm
          type={FILM}
          initial={seedFromAddFlowState(location.search)}
          collections={collections}
          onSubmit={onSubmit}
          submitLabel="Add film"
        />
      </main>
    </div>
  );
};

export default NewVideo;
