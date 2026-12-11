function fileToken(s: string): string {
  return s
    .normalize("NFKD")
    .replace(/[\u0300-\u036f]/g, "")
    .replace(/&/g, " and ")
    .replace(/[^A-Za-z0-9]+/g, "_")
    .replace(/^_+|_+$/g, "");
}

/** Generates a clean ASCII upload filename using the configured cvNamePrefix (default "CV"). */
export function cvFilename(title: string, company: string, prefix = "CV"): string {
  const cleanPrefix = fileToken(prefix) || "CV";
  const role = fileToken(title) || "Role";
  const comp = fileToken(company) || "Company";
  return `${cleanPrefix}_${role}_${comp}.pdf`;
}
