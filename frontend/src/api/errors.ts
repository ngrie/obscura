import { t } from '@/i18n'
import { ApiError } from './client'
import type { JobError } from './types'

export function errorText(err: unknown, opts: { minPasswordLength?: number } = {}): string {
  if (!(err instanceof ApiError)) return t('errors.unexpected')
  switch (err.code) {
    case 'network':
      return t('errors.network')
    case 'aborted':
      return t('errors.aborted')
    case 'wrong_password':
      return t('errors.wrongPassword')
    case 'weak_password':
      return opts.minPasswordLength
        ? t('errors.passwordTooShort', { n: opts.minPasswordLength })
        : t('errors.weakPassword')
    case 'rate_limited':
      return err.retryAfter
        ? t('errors.rateLimitedFor', { seconds: Math.ceil(err.retryAfter) })
        : t('errors.rateLimited')
    case 'busy':
      return t('errors.busy')
    case 'already_initialized':
      return t('errors.alreadyInitialized')
    case 'not_initialized':
      return t('errors.notInitialized')
    case 'too_large':
      return t('errors.tooLarge')
    case 'invalid_input':
    case 'bad_request':
      return t('errors.invalidInput')
    case 'not_found':
      return t('errors.notFound')
    case 'unauthorized':
      return t('errors.unauthorized')
    case 'forbidden_origin':
      return t('errors.forbiddenOrigin')
    case 'canceled':
      return t('errors.canceled')
    case 'conflict':
      return t('errors.conflict')
    default:
      return err.status >= 500
        ? t('errors.server', { status: err.status })
        : t('errors.other', { status: err.status || t('errors.networkStatus') })
  }
}

export function jobErrorText(error: JobError | undefined): string {
  switch (error) {
    case 'canceled':
      return t('jobErrors.canceled')
    case 'unsupported format':
      return t('jobErrors.unsupportedFormat')
    case 'invalid input':
      return t('jobErrors.invalidInput')
    case 'processing failed':
      return t('jobErrors.processingFailed')
    default:
      return t('jobErrors.failed')
  }
}
