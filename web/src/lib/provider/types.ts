// The transcription provider interface (docs/data-model.md section 3).

export interface ProviderResult {
  /** Full text of the current utterance so far. */
  text: string;
  /** true = utterance finished; the next result starts a new one. */
  final: boolean;
  startMs: number;
  endMs: number;
}

export interface TranscriptionProvider {
  start(audio: MediaStream | null, language: string): void;
  stop(): void;
  /** Set by the host. */
  onResult: (r: ProviderResult) => void;
}
