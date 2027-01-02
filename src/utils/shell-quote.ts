// Names and paths can contain spaces and symbols, so each is typed as one quoted word.

export const quoteForUnixShell = (text: string) => `'${text.replace(/'/g, `'\\''`)}'`;

export const quoteForPowerShell = (text: string) => `'${text.replace(/'/g, "''")}'`;

// Command Prompt has no way to quote these characters.
export const quoteForCommandPrompt = (text: string) => {
  if (/["%\r\n]/.test(text)) {
    throw new Error(`${text} cannot be used in Command Prompt. Use PowerShell instead.`);
  }
  return `"${text}"`;
};
