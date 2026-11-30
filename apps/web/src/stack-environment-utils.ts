export function isEncryptedEnvironmentFile(path: string): boolean {
  return path.endsWith('.age') || path.endsWith('.sops')
}
