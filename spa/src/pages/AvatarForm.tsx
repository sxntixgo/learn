/*
 * Choosing a picture (design §11.1).
 *
 * The whole of the validation lives in the API — this component's job is to
 * make the two outcomes legible: a face that changed, or a sentence saying
 * why it did not. It deliberately does NOT pre-validate the file's type or
 * size in the browser: doing so would produce a second, inevitably-drifting
 * copy of the rules in api-go/internal/profiles/avatar.go, and a check the user can
 * remove from their own devtools is not one worth maintaining. `accept` on
 * the input is an affordance for the file picker, nothing more.
 *
 * The preview is the file the person just chose, read locally, so they can
 * see it before committing. It is revoked on replacement — an object URL
 * that is never released keeps the whole file alive for the lifetime of the
 * document.
 */

import { useEffect, useRef, useState, useTransition } from 'react';
import { useRevalidator } from 'react-router';
import type { ProfileAvatar } from '../lib/api';
import Avatar from '../shell/Avatar';
import { AVATAR_ACCEPT } from '../lib/avatar';
import { removeAvatar, uploadAvatar } from '../lib/api';

async function uploadAvatarAction(
  formData: FormData
): Promise<{ ok: true; avatar: ProfileAvatar } | { ok: false; message: string }> {
  const file = formData.get('avatar');
  if (!(file instanceof File) || file.size === 0) {
    return { ok: false, message: 'Choose an image first.' };
  }
  try {
    const avatar = await uploadAvatar(
      await file.arrayBuffer(),
      file.type || 'application/octet-stream'
    );
    return { ok: true, avatar };
  } catch (err) {
    return {
      ok: false,
      message: err instanceof Error ? err.message : 'Could not upload that image.',
    };
  }
}

async function removeAvatarAction(): Promise<{ ok: true } | { ok: false; message: string }> {
  try {
    await removeAvatar();
    return { ok: true };
  } catch (err) {
    return {
      ok: false,
      message: err instanceof Error ? err.message : 'Could not remove your avatar.',
    };
  }
}
import { ErrorText } from '../daylight/ui';
import { useToast } from '../components/Toast';

export interface AvatarFormProps {
  avatar: ProfileAvatar;
}

export default function AvatarForm({ avatar: initial }: AvatarFormProps) {
  const { revalidate } = useRevalidator();
  const [isPending, startTransition] = useTransition();
  const [avatar, setAvatar] = useState<ProfileAvatar>(initial);
  const [preview, setPreview] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const toast = useToast();
  const inputRef = useRef<HTMLInputElement>(null);

  // One effect for the last preview still outstanding when this unmounts;
  // replacements are revoked as they happen, below.
  useEffect(() => {
    return () => {
      if (preview) URL.revokeObjectURL(preview);
    };
  }, [preview]);

  /**
   * Swaps the preview, releasing the object URL it replaces. Deliberately
   * says NOTHING about the error/message state: an earlier version cleared
   * both here, which meant calling it after a failed upload silently erased
   * the message that had just been set one line above. The refusal reached
   * the browser and vanished before it could be read.
   */
  function setPreviewFile(file: File | undefined) {
    setPreview((old) => {
      if (old) URL.revokeObjectURL(old);
      return file ? URL.createObjectURL(file) : null;
    });
    if (file === undefined && inputRef.current) inputRef.current.value = '';
  }

  /** Choosing a file from the picker: a new preview, and a clean slate. */
  function choose(file: File | undefined) {
    setError(null);
    setPreviewFile(file);
  }

  function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (isPending) return;
    const form = new FormData(event.currentTarget);
    setError(null);

    startTransition(async () => {
      const result = await uploadAvatarAction(form);
      if (!result.ok) {
        setError(result.message);
        // Drop the preview and restore the stored face. Nothing was saved,
        // so nothing should look as though it was — leaving a rejected file
        // on screen next to "that format is not accepted" reads as though it
        // half-worked. `setPreviewFile`, not `choose`, so the message above
        // survives.
        setPreviewFile(undefined);
        return;
      }
      setAvatar(result.avatar);
      setPreviewFile(undefined);
      toast('Picture saved');
      // The shell and the public page both draw this face.
      revalidate();
    });
  }

  function remove() {
    if (isPending) return;
    setError(null);
    startTransition(async () => {
      const result = await removeAvatarAction();
      if (!result.ok) {
        setError(result.message);
        return;
      }
      setAvatar({ kind: 'identicon', seed: avatar.seed });
      setPreviewFile(undefined);
      toast('Picture removed');
      revalidate();
    });
  }

  return (
    <form className="avatarform" onSubmit={submit}>
      {preview ? (
        <img className="avatar" src={preview} width={72} height={72} alt="" />
      ) : (
        <Avatar avatar={avatar} size={72} label={null} />
      )}
      <div className="grow stack8">
        <div className="dl-field">
          <label htmlFor="avatar">Profile picture</label>
          <input
            className="dl-input fileinput"
            ref={inputRef}
            id="avatar"
            name="avatar"
            type="file"
            accept={AVATAR_ACCEPT}
            onChange={(event) => choose(event.currentTarget.files?.[0])}
            disabled={isPending}
            aria-describedby="avatar-hint"
          />
          <span className="dl-hint" id="avatar-hint">
            JPEG, PNG or WebP, up to 2 MB. Camera and location details in the file are removed.
          </span>
        </div>
        <div className="chips">
          <button
            className="dl-btn is-primary"
            type="submit"
            disabled={isPending || preview === null}
          >
            {isPending ? 'Saving…' : 'Save picture'}
          </button>
          {avatar.kind === 'upload' ? (
            <button className="dl-btn" type="button" onClick={remove} disabled={isPending}>
              Use my identicon instead
            </button>
          ) : null}
        </div>
        {error ? <ErrorText>{error}</ErrorText> : null}
      </div>
    </form>
  );
}
