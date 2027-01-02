export const DEFAULT_TIMEOUT_MS: 3000;
export const MIN_TIMEOUT_MS: 50;
export const MAX_RESPONSE_BYTES: 65536;
export const DEFAULT_INTENT_TTL_SECONDS: 300;
export const MIN_INTENT_TTL_SECONDS: 1;
export const MAX_INTENT_TTL_SECONDS: 86400;
export const MAX_INTENT_SUBJECT_BYTES: 512;
export const DEFAULT_TOKEN_FIELD: 'botguard_token';
export const TOKEN_HEADER: 'X-BotGuard-Token';

export const APP_KEY_PATTERN: RegExp;
export const SECRET_ID_PATTERN: RegExp;
export const ACTION_PATTERN: RegExp;
export const REQUEST_ID_PATTERN: RegExp;
export const TOKEN_PATTERN: RegExp;
export const INTENT_HASH_PATTERN: RegExp;

export const REASON_TOKEN_INVALID: 'TOKEN_INVALID';
export const REASON_TOKEN_EXPIRED: 'TOKEN_EXPIRED';
export const REASON_TOKEN_CONSUMED: 'TOKEN_CONSUMED';
export const REASON_APP_MISMATCH: 'APP_MISMATCH';
export const REASON_ACTION_MISMATCH: 'ACTION_MISMATCH';
export const REASON_ORIGIN_NOT_ALLOWED: 'ORIGIN_NOT_ALLOWED';
export const REASON_INTENT_MISMATCH: 'INTENT_MISMATCH';

export const STEP_UP_FALLBACK: 'STEP_UP_FALLBACK';
export const STEP_UP_DEGRADED: 'STEP_UP_DEGRADED';
export const STEP_UP_HIGH_RISK: 'STEP_UP_HIGH_RISK';

export const REASON_IP_CHANGED: 'IP_CHANGED';
export const REASON_EXACT_IP_CHANGED: 'EXACT_IP_CHANGED';
export const REASON_VERIFY_IP_CHANGED: 'VERIFY_IP_CHANGED';

export const KIND_FALLBACK: 'fallback';
export const RISK_HIGH: 'high';
export const RISK_CAPACITY_DEGRADED: 'CAPACITY_DEGRADED';

export type StepUpReason =
  | typeof STEP_UP_FALLBACK
  | typeof STEP_UP_DEGRADED
  | typeof STEP_UP_HIGH_RISK;

export interface BotGuardErrorOptions {
  status?: number;
  code?: string | null;
  requestId?: string | null;
  cause?: unknown;
}

export class BotGuardError extends Error {
  readonly status: number;
  readonly code: string | null;
  readonly requestId: string | null;
  get httpStatus(): number;
  get errorCode(): string | null;
  constructor(message: string, options?: BotGuardErrorOptions);
}

export class CallerError extends BotGuardError {}

export interface UnknownResultErrorOptions extends BotGuardErrorOptions {
  retryAfter?: number | null;
  protocol?: boolean;
}

export class UnknownResultError extends BotGuardError {
  readonly retryAfter: number | null;
  readonly protocol: boolean;
  constructor(message: string, options?: UnknownResultErrorOptions);
}

export class ProtocolError extends UnknownResultError {
  readonly protocol: true;
  readonly retryAfter: null;
  constructor(message: string, options?: BotGuardErrorOptions);
}

export function isCallerError(err: unknown): err is CallerError;
export function isUnknownResultError(err: unknown): err is UnknownResultError;
export function isProtocolError(err: unknown): err is ProtocolError;

export function hashIntent(subject: string): string;

export class Signer {
  static readonly SCHEME: 'BG1-HMAC-SHA256';
  static readonly VERIFY_PATH: '/v1/verify';
  static readonly INTENT_SCHEME: 'BG1-INTENT-HMAC-SHA256';
  static readonly INTENT_PREFIX: 'bgi1';
  static readonly HEADER_SECRET_ID: 'X-BG-Secret-Id';
  static readonly HEADER_TIMESTAMP: 'X-BG-Timestamp';
  static readonly HEADER_NONCE: 'X-BG-Nonce';
  static readonly HEADER_SIGNATURE: 'X-BG-Signature';

  static hashIntent(subject: string): string;
  static canonical(
    method: string,
    path: string,
    timestamp: number,
    nonce: string,
    body: string | Uint8Array,
  ): string;
  static intentCanonical(
    appKey: string,
    action: string,
    exp: string | number,
    intentHash: string,
  ): string;
  static sign(secretKey: string | Uint8Array, canonical: string): string;
  static verify(secretKey: string | Uint8Array, canonical: string, signature: string): boolean;
  static newNonce(): string;
  static headers(
    secretId: string,
    secretKey: string | Uint8Array,
    body: string | Uint8Array,
    timestamp?: number,
    nonce?: string,
  ): Record<string, string>;
}

export interface VerifyResultJSON {
  passed: boolean;
  reason: string | null;
  app_key: string | null;
  action: string | null;
  verified_at: number | null;
  request_id: string;
  challenge_kind: string | null;
  risk_level: string | null;
  risk_reasons: string[];
  origin: string | null;
}

export interface VerifyPassFields {
  appKey: string;
  action: string;
  verifiedAt: number;
  requestId: string;
  challengeKind?: string | null;
  riskLevel?: string | null;
  riskReasons?: readonly string[];
  origin?: string | null;
}

export class VerifyResult {
  static readonly TOKEN_INVALID: typeof REASON_TOKEN_INVALID;
  static readonly TOKEN_EXPIRED: typeof REASON_TOKEN_EXPIRED;
  static readonly TOKEN_CONSUMED: typeof REASON_TOKEN_CONSUMED;
  static readonly APP_MISMATCH: typeof REASON_APP_MISMATCH;
  static readonly ACTION_MISMATCH: typeof REASON_ACTION_MISMATCH;
  static readonly ORIGIN_NOT_ALLOWED: typeof REASON_ORIGIN_NOT_ALLOWED;
  static readonly INTENT_MISMATCH: typeof REASON_INTENT_MISMATCH;
  static readonly STEP_UP_FALLBACK: typeof STEP_UP_FALLBACK;
  static readonly STEP_UP_DEGRADED: typeof STEP_UP_DEGRADED;
  static readonly STEP_UP_HIGH_RISK: typeof STEP_UP_HIGH_RISK;
  static readonly IP_CHANGED: typeof REASON_IP_CHANGED;
  static readonly EXACT_IP_CHANGED: typeof REASON_EXACT_IP_CHANGED;
  static readonly VERIFY_IP_CHANGED: typeof REASON_VERIFY_IP_CHANGED;

  readonly passed: boolean;
  readonly rejected: boolean;
  readonly reason: string | null;
  readonly appKey: string | null;
  readonly action: string | null;
  readonly verifiedAt: number | null;
  readonly requestId: string;
  readonly challengeKind: string | null;
  readonly riskLevel: string | null;
  readonly riskReasons: readonly string[];
  readonly origin: string | null;

  constructor(init: {
    passed: boolean;
    reason?: string | null;
    appKey?: string | null;
    action?: string | null;
    verifiedAt?: number | null;
    requestId: string;
    challengeKind?: string | null;
    riskLevel?: string | null;
    riskReasons?: readonly string[];
    origin?: string | null;
  });

  static ofPass(fields: VerifyPassFields): VerifyResult;
  static ofReject(reason: string, requestId?: string, extra?: Partial<VerifyResult>): VerifyResult;

  stepUp(): StepUpReason | null;
  ipChanged(): boolean;
  toJSON(): VerifyResultJSON;
}

export function newRequestId(): string;
export function isStepUp(reason: string | null | undefined): reason is StepUpReason;
export function isValidClientIp(value: unknown): value is string;
export function parseRetryAfter(header: string | null | undefined, nowMs: number): number | null;

export interface ClientOptions {
  appKey?: string;
  timeout?: number;
  retries?: number;
  fetch?: typeof globalThis.fetch;
  now?: () => number;
}

export interface SignIntentOptions {
  ttlSeconds?: number;
  now?: number | Date;
}

export interface VerifyRequestInput {
  appKey: string;
  token: unknown;
  action: string;
  requestId: string;
  clientIp?: string | null;
  intent?: string | null;
  intentHash?: string | null;
}

export interface VerifyCallOptions {
  signal?: AbortSignal;
}

export interface VerifyTokenOptions extends VerifyCallOptions {
  requestId?: string;
  clientIp?: string | null;
  intent?: string | null;
  intentHash?: string | null;
}

export class Client {
  static hashIntent(subject: string): string;

  readonly url: string;
  readonly secretId: string;
  readonly appKey: string | null;
  readonly timeout: number;
  readonly retries: number;

  constructor(endpoint: string, secretId: string, secretKey: string, options?: ClientOptions);
  signIntent(action: string, subject: string, options?: SignIntentOptions): string;
  verifyToken(token: unknown, action: string, options?: VerifyTokenOptions): Promise<VerifyResult>;
  verify(request: VerifyRequestInput, options?: VerifyCallOptions): Promise<VerifyResult>;
  toJSON(): {
    url: string;
    secretId: string;
    secretKey: '[REDACTED]';
    appKey: string | null;
    timeout: number;
    retries: number;
  };
  toString(): string;
}

export interface ExpressLikeRequest {
  headers?: Record<string, string | string[] | undefined>;
  body?: Record<string, unknown>;
  get?(name: string): string | undefined;
  botguard?: VerifyResult;
  [key: string]: unknown;
}

export interface ExpressLikeResponse {
  statusCode?: number;
  locals?: Record<string, unknown>;
  setHeader?(name: string, value: string): void;
  set?(name: string, value: string): unknown;
  status?(code: number): { json(body: unknown): unknown };
  end?(chunk?: string): void;
  [key: string]: unknown;
}

export type NextFunction = (err?: unknown) => void;

export interface GuardOptions<TReq = Request | ExpressLikeRequest, TRes = ExpressLikeResponse> {
  appKey?: string;
  tokenField?: string;
  tokenFrom?: (req: TReq) => unknown | Promise<unknown>;
  clientIpFrom?: (req: TReq) => string | null | undefined | Promise<string | null | undefined>;
  requestIdFrom?: (req: TReq) => string | Promise<string>;
  resolveIntent?: (req: TReq) => string | null | undefined | Promise<string | null | undefined>;
  allowFallback?: boolean;
  allowDegraded?: boolean;
  allowHighRisk?: boolean;
  rejectIpChange?: boolean;
  allowedOrigins?: readonly string[];
  onReject?: (req: TReq, res: TRes, result: VerifyResult, next: NextFunction) => unknown | Promise<unknown>;
  onError?: (req: TReq, res: TRes, err: unknown, next: NextFunction) => unknown | Promise<unknown>;
  logger?: { error?: (...args: unknown[]) => void } | null;
}

export interface GuardHandler<TReq = Request | ExpressLikeRequest, TRes = ExpressLikeResponse> {
  (request: TReq): Promise<VerifyResult>;
  (req: TReq, res: TRes, next: NextFunction): Promise<void>;
  check(request: TReq): Promise<VerifyResult>;
  middleware(req: TReq, res: TRes, next: NextFunction): Promise<void>;
}

export function createGuard<TReq = Request | ExpressLikeRequest, TRes = ExpressLikeResponse>(
  client: Client,
  action: string,
  options?: GuardOptions<TReq, TRes>,
): GuardHandler<TReq, TRes>;

export function validOriginPattern(pattern: string): boolean;
export function originAllowed(patterns: readonly string[], origin: string | null | undefined): boolean;
export function normalizeClientIp(raw: unknown): string;
export function rejectResponse(result: VerifyResult): {
  status: number;
  body: { code: string; reason: string | null; message: string };
};
export function errorResponse(err: unknown): {
  status: number;
  body: { code: string; message: string };
  retryAfter: number | null;
};
