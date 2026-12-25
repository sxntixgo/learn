/*
 * The five visibility toggles, the noindex switch, and the bio (design §11).
 *
 * THE ORDER OF THE OPTIONS IS THE POINT. Every section offers exactly the
 * three values the API and the database know about, listed least-visible
 * first, and every one of them starts at "Only me" for an account that has
 * never touched this screen — a privacy control shipped defaulted-open is
 * not a privacy control (§11). Nothing here invents a fourth state, and
 * nothing here defaults a control to anything but what the server sent.
 *
 * The feed and the heatmap are two separate rows and must stay that way:
 * one reveals WHAT you study, the other WHEN you are at your desk.
 */

import { useState, useTransition } from 'react';
import { useRevalidator } from 'react-router';
import type { ProfileSection, ProfileSettings, SectionVisibility } from '../lib/api';
import { updateProfileSettings } from '../lib/api';
import type { ProfileSettingsUpdateRequest } from '../lib/api';

type SaveProfileSettingsResult =
  { ok: true; settings: ProfileSettings } | { ok: false; message: string };

async function saveProfileSettingsAction(
  update: ProfileSettingsUpdateRequest
): Promise<SaveProfileSettingsResult> {
  try {
    return { ok: true, settings: await updateProfileSettings(update) };
  } catch (err) {
    return {
      ok: false,
      message: err instanceof Error ? err.message : 'Could not save your profile settings.',
    };
  }
}
import { ErrorText } from '../daylight/ui';
import { useToast } from '../components/Toast';

const SECTIONS: { section: ProfileSection; label: string; reveals: string }[] = [
  { section: 'badges', label: 'Badges', reveals: 'What you’ve earned' },
  { section: 'degrees', label: 'Degrees', reveals: 'Earned, and progress toward unearned' },
  { section: 'courses', label: 'Courses', reveals: 'Completed and in progress, shown separately' },
  { section: 'activity_feed', label: 'Activity feed', reveals: 'What you study' },
  { section: 'activity_heatmap', label: 'Activity heatmap', reveals: 'When you’re at your desk' },
];

const VISIBILITIES: { value: SectionVisibility; label: string }[] = [
  { value: 'private', label: 'Only me' },
  { value: 'signed_in', label: 'Signed-in people' },
  { value: 'public', label: 'Anyone with the link' },
];

export interface ProfileSettingsFormProps {
  settings: ProfileSettings;
}

export default function ProfileSettingsForm({ settings: initial }: ProfileSettingsFormProps) {
  const { revalidate } = useRevalidator();
  const toast = useToast();
  const [isPending, startTransition] = useTransition();
  const [saved, setSaved] = useState<ProfileSettings>(initial);
  const [bio, setBio] = useState(initial.bio ?? '');
  const [error, setError] = useState<string | null>(null);

  const bioChanged = bio.trim() !== (saved.bio ?? '').trim();

  /** Saves one change right away. `saved` is what the server last said, so a refused change jumps back. */
  function save(update: ProfileSettingsUpdateRequest, done: string) {
    if (isPending) return;
    setError(null);
    startTransition(async () => {
      const result = await saveProfileSettingsAction(update);
      if (!result.ok) {
        setError(result.message);
        return;
      }
      setSaved(result.settings);
      if (update.bio !== undefined) setBio(result.settings.bio ?? '');
      toast(done);
      revalidate();
    });
  }

  return (
    <>
      {error ? <ErrorText>{error}</ErrorText> : null}

      <section className="dl-card" aria-labelledby="visibility-heading">
        <h2 id="visibility-heading">What people can see</h2>
        {SECTIONS.map(({ section, label, reveals }) => (
          <div className="dl-setting" key={section}>
            <label htmlFor={`visibility-${section}`}>
              {label}
              <small>{reveals}</small>
            </label>
            <select
              id={`visibility-${section}`}
              className="dl-select"
              value={saved.visibility[section]}
              disabled={isPending}
              onChange={(event) =>
                save(
                  { visibility: { [section]: event.target.value as SectionVisibility } },
                  `${label} changed`
                )
              }
            >
              {VISIBILITIES.map((option) => (
                <option key={option.value} value={option.value}>
                  {option.label}
                </option>
              ))}
            </select>
          </div>
        ))}
        <div className="dl-setting">
          <label htmlFor="profile-noindex">
            Ask search engines not to index my profile
            <small>Turning this off does not make a private section public</small>
          </label>
          <input
            id="profile-noindex"
            className="dl-switch"
            type="checkbox"
            checked={saved.noindex}
            disabled={isPending}
            onChange={(event) =>
              save(
                { noindex: event.target.checked },
                event.target.checked ? 'Hidden from search engines' : 'Shown to search engines'
              )
            }
          />
        </div>
      </section>

      <section className="dl-card stack8" aria-label="Bio">
        <div className="dl-field">
          <label htmlFor="profile-bio">Bio</label>
          <textarea
            id="profile-bio"
            className="dl-input"
            value={bio}
            rows={4}
            maxLength={2000}
            disabled={isPending}
            aria-describedby="bio-hint"
            onChange={(event) => setBio(event.target.value)}
          />
          <span className="dl-hint" id="bio-hint">
            Shown to everyone who can open your profile. Up to 2,000 characters.
          </span>
        </div>
        <div className="chips">
          <button
            type="button"
            className="dl-btn is-primary"
            onClick={() => save({ bio }, 'Bio saved')}
            disabled={isPending || !bioChanged}
            aria-busy={isPending}
          >
            {isPending && bioChanged ? 'Saving…' : 'Save bio'}
          </button>
        </div>
      </section>
    </>
  );
}
