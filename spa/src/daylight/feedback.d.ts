export declare const FEEDBACK_LIMITS: {
  pictures: number;
  bytes: number;
  message: number;
  types: string[];
};
/** Why a picture can't go along (count = pictures already added), or "" when it can. */
export declare function pictureProblem(file: { type: string; size: number }, count: number): string;
export interface FeedbackSend {
  message: string;
  page: string;
  pictures: File[];
}
export interface FeedbackApi {
  /** Whether the app's server has feedback set up (show the button only then). */
  enabled(): Promise<boolean>;
  /** Rejects with the server's sentence. */
  send(feedback: FeedbackSend): Promise<unknown>;
}
export declare function feedbackOverHttp(
  url: string,
  options?: { headers?: Record<string, string> | (() => Record<string, string>) }
): FeedbackApi;
/** Opens the dialog; true when something was sent, false when it was closed. */
export declare function openFeedback(options: {
  send: (feedback: FeedbackSend) => Promise<unknown>;
  page?: string;
}): Promise<boolean>;
