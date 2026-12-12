import { createHash } from 'node:crypto'
// Match the GUI's existing catalog format.
export const md5 = (text: string) => createHash('md5').update(text).digest('hex')
