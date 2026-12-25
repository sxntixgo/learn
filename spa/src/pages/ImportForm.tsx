/*
 * The import form + live progress area (design plan phase 5). Ported from
 * web/app/admin/imports/ImportForm.tsx — the reader loop is verbatim, and so
 * is the URL: POST /admin/imports/stream is now relayed by the Go webui
 * (api-go/internal/webui) to the API's streamed import endpoint instead of a
 * Next route handler, but it stays same-origin NDJSON. This component reads
 * it chunk by chunk with the Streams API rather than waiting for the whole
 * response, since the whole point of streaming is showing progress before
 * the import finishes.
 *
 * The history list below (rendered from this route's loader data) refreshes
 * via revalidate() once the stream ends, success or failure — design brief:
 * "A failed import must still leave an import_runs row", and this is what
 * makes that row show up without a manual reload.
 */

import { useRef, useState } from 'react';
import { useRevalidator } from 'react-router';
import type { ImportProgressEvent } from '../lib/api';
import { Field } from '../components/form';
import { ErrorText, Icon, Note } from '../daylight/ui';

const STAGE_ORDER: ImportProgressEvent['stage'][] = ['cloning', 'validating', 'parsing', 'writing'];

const STAGE_LABELS: Record<ImportProgressEvent['stage'], string> = {
  cloning: 'Cloning',
  validating: 'Validating',
  parsing: 'Parsing',
  writing: 'Writing',
  done: 'Done',
  failed: 'Failed',
};

type StageStatus = 'pending' | 'active' | 'complete' | 'failed';

function stageStatus(
  stage: ImportProgressEvent['stage'],
  events: ImportProgressEvent[]
): StageStatus {
  const index = STAGE_ORDER.indexOf(stage);
  const reachedIndex = STAGE_ORDER.reduce(
    (acc, s, i) => (events.some((e) => e.stage === s) ? i : acc),
    -1
  );
  const terminal = events.find((e) => e.stage === 'done' || e.stage === 'failed');

  if (index < reachedIndex) return 'complete';
  if (index > reachedIndex) return 'pending';
  // index === reachedIndex: this is the furthest stage reached so far.
  if (terminal?.stage === 'done') return 'complete';
  if (terminal?.stage === 'failed') return 'failed';
  return 'active';
}

/** Parses complete NDJSON lines out of `buffer`, returning the parsed events and whatever partial line is left. */
function parseNdjsonChunk(buffer: string): { events: ImportProgressEvent[]; rest: string } {
  const lines = buffer.split('\n');
  const rest = lines.pop() ?? '';
  const events = lines
    .filter((line) => line.trim() !== '')
    .map((line) => JSON.parse(line) as ImportProgressEvent);
  return { events, rest };
}

export default function ImportForm() {
  const revalidator = useRevalidator();
  const [url, setUrl] = useState('');
  const [ref, setRef] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [events, setEvents] = useState<ImportProgressEvent[]>([]);
  const [requestError, setRequestError] = useState<string | null>(null);
  const bufferRef = useRef('');

  const terminal = events.find((e) => e.stage === 'done' || e.stage === 'failed');

  async function handleSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (submitting) return;

    setSubmitting(true);
    setEvents([]);
    setRequestError(null);
    bufferRef.current = '';

    try {
      const res = await fetch('/admin/imports/stream', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ url, ref: ref.trim() === '' ? undefined : ref.trim() }),
      });

      if (!res.ok || !res.body) {
        const parsed = (await res.json().catch(() => null)) as { message?: string } | null;
        throw new Error(parsed?.message ?? `Import request failed (${res.status}).`);
      }

      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        bufferRef.current += decoder.decode(value, { stream: true });
        const { events: newEvents, rest } = parseNdjsonChunk(bufferRef.current);
        bufferRef.current = rest;
        if (newEvents.length > 0) {
          setEvents((prev) => [...prev, ...newEvents]);
        }
      }
      if (bufferRef.current.trim() !== '') {
        setEvents((prev) => [...prev, JSON.parse(bufferRef.current) as ImportProgressEvent]);
      }

      revalidator.revalidate();
    } catch (err) {
      setRequestError(err instanceof Error ? err.message : 'The import request failed.');
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div className="stack16">
      <form className="formstack" onSubmit={handleSubmit}>
        <Field
          label="Repository URL"
          name="url"
          type="url"
          required
          placeholder="https://github.com/org/course-repo.git"
          value={url}
          onChange={(e) => setUrl(e.target.value)}
          disabled={submitting}
        />
        <Field
          label="Branch or tag, optional"
          name="ref"
          placeholder="main"
          value={ref}
          onChange={(e) => setRef(e.target.value)}
          disabled={submitting}
          hint="Empty means the default branch of the repository."
        />
        <button
          type="submit"
          className="dl-btn is-primary"
          disabled={submitting}
          aria-busy={submitting}
        >
          {submitting ? 'Importing…' : 'Import course'}
        </button>
      </form>

      {requestError ? <ErrorText>{requestError}</ErrorText> : null}

      {events.length > 0 ? (
        <div className="stack16" aria-live="polite">
          <ol className="steps">
            {STAGE_ORDER.map((stage) => {
              const status = stageStatus(stage, events);
              return (
                <li key={stage} data-status={status}>
                  {status === 'complete' ? (
                    <Icon name="check" size={20} />
                  ) : status === 'failed' ? (
                    <Icon name="warn" size={20} />
                  ) : status === 'active' ? (
                    <i className="dl-spin" aria-hidden="true" />
                  ) : (
                    <i className="ring" aria-hidden="true" />
                  )}
                  {STAGE_LABELS[stage]}
                  <span className="dl-sr">, {status}</span>
                </li>
              );
            })}
          </ol>
          {terminal?.stage === 'done' ? (
            <Note tone="ok">
              Imported <b className="inlineb">{terminal.slug}</b>
              {terminal.commitSha ? (
                <>
                  {' '}
                  at <code>{terminal.commitSha.slice(0, 7)}</code>
                </>
              ) : null}
            </Note>
          ) : null}
          {terminal?.stage === 'failed' ? (
            <Note tone="err">
              <b>
                Import failed
                {terminal.problems
                  ? `, ${terminal.problems.length} ${terminal.problems.length === 1 ? 'problem' : 'problems'}`
                  : ''}
              </b>
              <ul className="bullets">
                {(terminal.problems ?? []).map((problem, index) => (
                  <li key={`${terminal.importRunId ?? 'run'}-problem-${index}`}>{problem}</li>
                ))}
              </ul>
            </Note>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
