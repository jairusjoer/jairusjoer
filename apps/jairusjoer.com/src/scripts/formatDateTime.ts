import { site } from '@config';

const formatter = new Intl.DateTimeFormat(site.locale, site?.datetime);

export function formatDateTime(date: Date) {
  return formatter.format(date);
}
