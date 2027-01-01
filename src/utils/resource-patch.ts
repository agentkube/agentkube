import { isEqual } from 'lodash';

export interface PatchOperation {
  op: 'test' | 'add' | 'replace' | 'remove';
  path: string;
  value?: unknown;
}

type Fields = Record<string, unknown>;

// The cluster sets these itself, so edits to them are not sent
const CLUSTER_FIELDS = new Set([
  '/status',
  '/metadata/creationTimestamp',
  '/metadata/generation',
  '/metadata/managedFields',
  '/metadata/resourceVersion',
  '/metadata/selfLink',
  '/metadata/uid',
]);

const isObject = (value: unknown): value is Fields =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

const read = (fields: Fields, key: string) =>
  Object.prototype.hasOwnProperty.call(fields, key) ? fields[key] : undefined;

const escapeKey = (key: string) => key.replace(/~/g, '~0').replace(/\//g, '~1');

const compare = (original: Fields, edited: Fields, parent: string): PatchOperation[] =>
  [...new Set([...Object.keys(original), ...Object.keys(edited)])].flatMap((key): PatchOperation[] => {
    const path = `${parent}/${escapeKey(key)}`;
    if (CLUSTER_FIELDS.has(path)) return [];

    const before = read(original, key);
    const after = read(edited, key);
    if (isEqual(before, after)) return [];
    if (isObject(before) && isObject(after)) return compare(before, after, path);

    // The test makes the cluster refuse the whole patch if someone else has
    // changed this value. For a new field, null means "not there yet".
    const test: PatchOperation = { op: 'test', path, value: before ?? null };
    if (after === undefined) return [test, { op: 'remove', path }];
    return [test, { op: before === undefined ? 'add' : 'replace', path, value: after }];
  });

/**
 * Lists the changes between two versions of a resource as a JSON Patch.
 * Only edited fields are sent, so everything else on the cluster stays as it is.
 * A list counts as one value: if any item changed, the whole list is replaced.
 */
export const createResourcePatch = (original: unknown, edited: unknown): PatchOperation[] => {
  if (!isObject(original) || !isObject(edited)) {
    throw new Error('The YAML must describe one resource.');
  }
  return compare(original, edited, '');
};

/** The cluster's copy no longer matches the one the edit started from. */
export class ResourceChangedError extends Error {
  constructor() {
    super('The resource has changed on the cluster since it was opened.');
    this.name = 'ResourceChangedError';
  }
}

/** Turns a refused patch into an error that can be shown to the user. */
export const patchError = (status: number, body: string): Error => {
  let reply: any;
  try {
    reply = JSON.parse(body);
  } catch {
    return new Error(`Failed to update resource (${status}): ${body}`);
  }

  // A failed test only gets this general message. Invalid values and refusals
  // by a cluster policy are also 422, but say what is wrong.
  if (status === 409 || (status === 422 && reply?.message?.startsWith('the server rejected our request'))) {
    return new ResourceChangedError();
  }

  // For a value of the wrong type, the cluster repeats the whole resource before the reason
  const message = reply?.message?.replace(/^[\s\S]*Invalid value: "\{[\s\S]*\}": /, '');
  return new Error(message || `Failed to update resource (${status})`);
};
