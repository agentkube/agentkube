import { OPERATOR_URL } from '@/config';

interface ApiResource {
  name: string;
  kind: string;
}

/**
 * Asks the cluster what it calls a kind in addresses, for example "ingresses"
 * for Ingress. This also works for custom resources, which guessing cannot.
 */
export async function getPluralName(
  clusterName: string,
  apiGroup: string,
  apiVersion: string,
  kind: string
): Promise<string> {
  const group = apiGroup ? `apis/${apiGroup}` : 'api';
  const response = await fetch(`${OPERATOR_URL}/clusters/${clusterName}/${group}/${apiVersion}`);

  if (!response.ok) {
    throw new Error(`Could not ask the cluster about ${kind} (status ${response.status})`);
  }

  const { resources = [] }: { resources?: ApiResource[] } = await response.json();
  // Names with a slash are parts of a resource, such as "pods/log"
  const match = resources.find(resource => resource.kind === kind && !resource.name.includes('/'));

  if (!match) {
    throw new Error(`This cluster has no ${kind} in ${apiGroup ? `${apiGroup}/` : ''}${apiVersion}`);
  }

  return match.name;
}
