import { useCallback, useEffect, useRef, useState } from 'react';
import { os } from '@neutralinojs/lib';

import { bridge, request, type CoreError } from '../lib/core-bridge';
import type {
  FileTranscribeJob,
  FileTranscribeJobEvent,
  FileTranscribeRunInput,
} from '../types';
import { formatBytes } from '../lib/format';
import { AlertIcon, RefreshIcon, StopIcon } from './Icons';

interface Props {
  coreOnline: boolean;
}

const AUDIO_EXTENSIONS = ['wav', 'mp3', 'm4a', 'flac', 'ogg', 'opus', 'webm', 'mp4', 'mpeg', 'mpga'];

export function FileTranscribeCard({ coreOnline }: Props) {
  const [job, setJob] = useState<FileTranscribeJob | null>(null);
  const [jobError, setJobError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [importing, setImporting] = useState(false);

  const jobIdRef = useRef<string | null>(null);

  // ------------------------------------------------------------------
  // Event subscriptions via CoreBridge
  // ------------------------------------------------------------------

  useEffect(() => {
    const offProgress = bridge.on('job.progress', (evt) => {
      const payload = evt.payload as FileTranscribeJobEvent;
      if (jobIdRef.current && payload.jobId !== jobIdRef.current) return;
      if (payload.jobId) jobIdRef.current = payload.jobId;
      setJob((prev) =>
        prev && prev.id === payload.jobId
          ? {
              ...prev,
              progress: payload.progress ?? prev.progress,
              status: payload.status ?? prev.status,
              stage: payload.stage ?? prev.stage,
              part: payload.part ?? prev.part,
              totalParts: payload.totalParts ?? prev.totalParts,
            }
          : prev,
      );
    });

    const offDone = bridge.on('job.done', (evt) => {
      const payload = evt.payload as FileTranscribeJobEvent;
      if (jobIdRef.current && payload.jobId !== jobIdRef.current) return;
      if (payload.jobId) jobIdRef.current = payload.jobId;
      setBusy(false);
      setImporting(false);
      setJob((prev) =>
        prev && prev.id === payload.jobId
          ? {
              ...prev,
              status: 'done',
              progress: 100,
              text: payload.text,
              stage: undefined,
              part: undefined,
              totalParts: undefined,
            }
          : prev,
      );
    });

    const offError = bridge.on('job.error', (evt) => {
      const payload = evt.payload as FileTranscribeJobEvent;
      if (jobIdRef.current && payload.jobId !== jobIdRef.current) return;
      if (payload.jobId) jobIdRef.current = payload.jobId;
      setBusy(false);
      setImporting(false);
      setJob((prev) =>
        prev && prev.id === payload.jobId
          ? {
              ...prev,
              status: 'error',
              error: payload.error,
              stage: undefined,
              part: undefined,
              totalParts: undefined,
            }
          : prev,
      );
      setJobError(payload.error ?? 'Transcription failed.');
    });

    return () => {
      offProgress();
      offDone();
      offError();
    };
  }, []);

  // ------------------------------------------------------------------
  // Handlers
  // ------------------------------------------------------------------

  const pickAndTranscribe = useCallback(async () => {
    if (!coreOnline) return;
    setJobError(null);
    setBusy(true);
    setImporting(true);

    try {
      // NeutralinoJS os.showOpenDialog returns a string[] of selected paths.
      const paths = (await (os as any).showOpenDialog('openFile')) as string[];

      if (!paths || paths.length === 0) {
        setBusy(false);
        setImporting(false);
        return;
      }
      const sourcePath = paths[0];

      const res = await request<{ jobId: string }>('transcribe.file', {
        sourcePath,
      } as FileTranscribeRunInput, { timeoutMs: 10_000 });

      jobIdRef.current = res.jobId;
      setJob({
        id: res.jobId,
        recordingId: '',
        status: 'pending',
        progress: 0,
        sourcePath,
        createdAt: new Date().toISOString(),
        updatedAt: new Date().toISOString(),
      } as FileTranscribeJob);
    } catch (err) {
      const ce = err as CoreError;
      setJobError(ce?.message ?? 'Failed to start transcription.');
      setBusy(false);
      setImporting(false);
    }
  }, [coreOnline]);

  const cancelJob = useCallback(async () => {
    const id = jobIdRef.current;
    if (!id) return;
    setBusy(true);
    try {
      await request('jobs.cancel', { jobId: id }, { timeoutMs: 10_000 });
    } catch (err) {
      const ce = err as CoreError;
      setJobError(ce?.message ?? 'Cancel failed.');
    } finally {
      setBusy(false);
      setImporting(false);
      jobIdRef.current = null;
    }
  }, []);

  const refreshJob = useCallback(async () => {
    const id = jobIdRef.current;
    if (!id) return;
    try {
      const res = await request<{ job: FileTranscribeJob }>('jobs.get', { jobId: id }, {
        timeoutMs: 10_000,
      });
      setJob(res.job);
    } catch (err) {
      const ce = err as CoreError;
      setJobError(ce?.message ?? 'Failed to refresh job.');
    }
  }, []);

  const terminal = job?.status === 'done' || job?.status === 'error' || job?.status === 'cancelled';

  return (
    <section className="card file-transcribe-card" aria-labelledby="file-transcribe-title">
      <div className="card-head">
        <h2 id="file-transcribe-title">Import audio → text</h2>
      </div>

      <div className="block-label">
        <span>Import an audio file and transcribe it with your configured STT provider.</span>
      </div>

      {!job && !jobError ? (
        <div className="row wrap">
          <button
            type="button"
            className="btn primary"
            onClick={pickAndTranscribe}
            disabled={!coreOnline || busy}
          >
            <RefreshIcon size={14} /> Import audio
          </button>
          <p className="muted small">
            Supported: {AUDIO_EXTENSIONS.join(', ')}. Max 25 MB per file.
          </p>
        </div>
      ) : null}

      {job && (
        <div className="job-panel">
          <div className="job-head">
            <span className="job-file">{job.sourcePath?.split('\\').pop()?.split('/').pop() ?? job.sourcePath}</span>
            <span className={`job-status ${job.status}`}>{job.status}</span>
          </div>
          <div
            className="job-meter"
            role="meter"
            aria-label="Transcription progress"
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={job.progress}
          >
            <div className="job-meter-fill" style={{ width: `${job.progress}%` }} />
          </div>
          <div className="job-meta">
            <span>{job.progress}%</span>
            {job.stage && <span>· {job.stage}</span>}
            {job.part != null && job.totalParts != null && job.part > 0 && <span>· part {job.part} of {job.totalParts}</span>}
            {job.providerId && <span>· {job.providerId}</span>}
            {job.modelId && <span>· {job.modelId}</span>}
            {job.sourceSize != null && <span>· {formatBytes(job.sourceSize)}</span>}
          </div>
          <div className="job-actions">
            {!terminal && (
              <button type="button" className="btn danger" onClick={cancelJob} disabled={busy}>
                <StopIcon size={14} /> Cancel
              </button>
            )}
            {terminal && job.status === 'done' && (
              <button type="button" className="btn ghost" onClick={refreshJob}>
                <RefreshIcon size={14} /> Refresh
              </button>
            )}
          </div>
          {job.text && (
            <div className="job-text">
              <h3>Transcript</h3>
              <p>{job.text}</p>
            </div>
          )}
        </div>
      )}

      {jobError && (
        <div className="alert alert-error" role="alert">
          <AlertIcon size={14} /> {jobError}
        </div>
      )}

      {importing && (
        <p className="muted small">Importing audio…</p>
      )}
    </section>
  );
}
