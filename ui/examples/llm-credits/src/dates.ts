// Times as a person reads them: the viewer's zone unless the product names one. The exact instant stays in the page (a <time>'s
// dateTime, the server's own string); this is only the words. A string that is not a time is shown as it came, never as "Invalid Date".
function format(iso: string, timeZone: string | undefined, fields: Intl.DateTimeFormatOptions): string {
  const at = new Date(iso);
  if (Number.isNaN(at.getTime())) return iso;
  return new Intl.DateTimeFormat("en-US", { ...fields, ...(timeZone === undefined ? {} : { timeZone }) }).format(at);
}

export const formatDay = (iso: string, timeZone?: string): string => format(iso, timeZone, { month: "short", day: "numeric", year: "numeric" });

export const formatInstant = (iso: string, timeZone?: string): string => format(iso, timeZone, { month: "short", day: "numeric", year: "numeric", hour: "numeric", minute: "2-digit", timeZoneName: "short" });
