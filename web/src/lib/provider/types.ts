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
  /**
   * Set by the host. Called when the provider has stopped and won't recover by
   * itself, such as when the microphone is blocked. The message is shown to
   * the host as is. start() may be called again to retry.
   */
  onError?: (message: string) => void;
}
