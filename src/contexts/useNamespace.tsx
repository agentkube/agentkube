import React, { createContext, useContext, useState, useEffect, ReactNode, useCallback, useRef, useLayoutEffect } from 'react';
import { useSearchParams, useLocation } from 'react-router-dom';
import { getNamespaces } from '@/api/internal/resources';
import { useCluster } from '@/contexts/clusterContext';
import { V1Namespace } from '@kubernetes/client-node';
import { OPERATOR_WS_URL } from '@/config';

interface NamespaceContextType {
  namespaces: V1Namespace[];
  availableNamespaces: string[];
  selectedNamespaces: string[];
  setSelectedNamespaces: (namespaces: string[]) => void;
  loading: boolean;
  error: string | null;
  isNamespacePickerOpen: boolean;
  openNamespacePicker: () => void;
  closeNamespacePicker: () => void;
}

// One shared empty list, so pages do not see a new one on every render
const NOTHING_LOADED: never[] = [];

const NamespaceContext = createContext<NamespaceContextType | undefined>(undefined);

export const NamespaceProvider: React.FC<{ children: ReactNode }> = ({ children }) => {
  const [loadedNamespaces, setNamespaces] = useState<V1Namespace[]>([]);
  const [loadedSelection, setSelectedNamespacesInternal] = useState<string[]>([]);
  const [loadedCluster, setLoadedCluster] = useState<string | null>(null);
  const [isLoading, setLoading] = useState(true);
  const [loadError, setError] = useState<string | null>(null);
  const [isNamespacePickerOpen, setIsNamespacePickerOpen] = useState(false);
  const { currentContext } = useCluster();
  const [searchParams, setSearchParams] = useSearchParams();
  const location = useLocation();

  // Ref to track if all namespaces were selected
  const isAllSelectedRef = useRef<boolean>(false);

  // Track the last URL pathname+search to detect navigation
  const lastLocationRef = useRef<string>('');

  // Until this cluster has answered, show nothing rather than the last one's
  const isCurrent = !currentContext || loadedCluster === currentContext.name;
  const namespaces = isCurrent ? loadedNamespaces : NOTHING_LOADED;
  const selectedNamespaces = isCurrent ? loadedSelection : NOTHING_LOADED;
  const loading = isLoading || !isCurrent;
  const error = isCurrent ? loadError : null;

  // Compute available namespaces
  const availableNamespaces = namespaces
    .map(ns => ns.metadata?.name)
    .filter(Boolean) as string[];
  availableNamespaces.sort((a, b) => a.localeCompare(b));

  // Get URL namespace
  const urlNamespace = searchParams.get('namespace');

  // Get current location key to detect navigation
  const currentLocationKey = location.pathname + location.search;

  // Sync URL namespace when navigation occurs (location changes)
  useLayoutEffect(() => {
    // Skip if namespaces haven't been loaded yet
    if (availableNamespaces.length === 0) return;

    // Only process if location has actually changed (navigation occurred)
    if (currentLocationKey === lastLocationRef.current) return;

    lastLocationRef.current = currentLocationKey;

    if (urlNamespace && availableNamespaces.includes(urlNamespace)) {
      // URL has a valid namespace - select only that namespace
      setSelectedNamespacesInternal([urlNamespace]);
    }
    // Note: If URL doesn't have namespace or it's invalid, keep current selection
  }, [currentLocationKey, urlNamespace, availableNamespaces]);

  // Wrapper for setSelectedNamespaces that also clears URL param
  const setSelectedNamespaces = useCallback((namespaces: string[]) => {
    setSelectedNamespacesInternal(namespaces);

    // Clear the namespace param from URL when user manually changes selection
    // This prevents the URL from overriding user's choice on next render
    const currentUrlNamespace = searchParams.get('namespace');
    if (currentUrlNamespace) {
      setSearchParams(params => {
        params.delete('namespace');
        return params;
      }, { replace: true });
    }

    // Update isAllSelectedRef
    isAllSelectedRef.current = namespaces.length > 0 && namespaces.length === availableNamespaces.length;
  }, [searchParams, setSearchParams, availableNamespaces]);

  const handleNamespaceEvent = useCallback((kubeEvent: any) => {
    const { type, object: namespace } = kubeEvent;

    if (!namespace || !namespace.metadata) return;

    setNamespaces(prevNamespaces => {
      const newNamespaces = [...prevNamespaces];
      const existingIndex = newNamespaces.findIndex(
        ns => ns.metadata?.name === namespace.metadata.name
      );

      switch (type) {
        case 'ADDED':
          if (existingIndex === -1) {
            newNamespaces.push(namespace);
            // If all namespaces were selected, include the new one too
            if (isAllSelectedRef.current) {
              const namespaceName = namespace.metadata?.name;
              if (namespaceName) {
                setSelectedNamespacesInternal(prev => [...prev, namespaceName]);
              }
            }
          }
          break;

        case 'MODIFIED':
          if (existingIndex !== -1) {
            newNamespaces[existingIndex] = namespace;
          }
          break;

        case 'DELETED':
          if (existingIndex !== -1) {
            newNamespaces.splice(existingIndex, 1);
            // If the deleted namespace was selected, remove it from selection
            const deletedName = namespace.metadata?.name;
            if (deletedName) {
              setSelectedNamespacesInternal(prev => prev.filter(name => name !== deletedName));
            }
          }
          break;

        case 'ERROR':
          console.error('Namespace watch error:', namespace.message);
          break;

        default:
          break;
      }
      return newNamespaces;
    });
  }, []);

  // Load the cluster's namespaces, then keep them up to date
  useEffect(() => {
    if (!currentContext) {
      setError('No cluster context available');
      setLoading(false);
      return;
    }

    // Cleared on a switch, so nothing from the last cluster is used after it
    let active = true;
    let socket: WebSocket | null = null;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const clusterName = currentContext.name;

    const connect = () => {
      const ws = new WebSocket(`${OPERATOR_WS_URL}/clusters/${clusterName}/api/v1/namespaces?watch=1`);
      socket = ws;

      ws.onmessage = (event) => {
        if (!active) return;

        try {
          const kubeEvent = JSON.parse(event.data);
          if (kubeEvent.type && kubeEvent.object) {
            handleNamespaceEvent(kubeEvent);
          }
        } catch (err) {
          console.warn('Failed to parse namespace WebSocket message:', err);
        }
      };

      ws.onclose = (event) => {
        if (active && event.code !== 1000 && event.code !== 1001) {
          timer = setTimeout(connect, 5000);
        }
      };

      ws.onerror = (error) => {
        if (active) console.error('Namespace WebSocket error:', error);
      };
    };

    const load = async () => {
      try {
        setLoading(true);
        const namespacesData = await getNamespaces(clusterName);
        if (!active) return;

        // Extract namespace names
        const namespaceNames = namespacesData
          .map(ns => ns.metadata?.name)
          .filter(Boolean) as string[];

        // Check if there's a namespace query parameter in the URL
        const currentUrlNamespace = searchParams.get('namespace');

        if (currentUrlNamespace && namespaceNames.includes(currentUrlNamespace)) {
          // If URL has a specific namespace, select it
          setSelectedNamespacesInternal([currentUrlNamespace]);
          isAllSelectedRef.current = false;
        } else {
          // Initially select all namespaces
          setSelectedNamespacesInternal(namespaceNames);
          isAllSelectedRef.current = true;
        }

        setNamespaces(namespacesData);

        // Update location ref after initial setup
        lastLocationRef.current = location.pathname + location.search;

        setError(null);
      } catch (err) {
        if (!active) return;
        console.error('Failed to fetch namespaces:', err);
        // Keep this cluster's own list if it was only a refresh that failed
        if (loadedCluster !== clusterName) {
          setNamespaces([]);
          setSelectedNamespacesInternal([]);
        }
        setError(err instanceof Error ? err.message : 'Failed to fetch namespaces');
      }

      setLoadedCluster(clusterName);
      setLoading(false);
      connect();
    };

    load();

    return () => {
      active = false;
      clearTimeout(timer);
      socket?.close();
    };
  }, [currentContext, handleNamespaceEvent]);

  const handleKeyDown = useCallback((e: KeyboardEvent) => {
    // Check for Ctrl+N or Cmd+N
    if ((e.ctrlKey || e.metaKey) && (e.key === 'n' || e.key === 'N')) {
      e.preventDefault(); // Prevent default browser behavior
      setIsNamespacePickerOpen(true);
    }
  }, []);

  useEffect(() => {
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [handleKeyDown]);

  const openNamespacePicker = () => setIsNamespacePickerOpen(true);
  const closeNamespacePicker = () => setIsNamespacePickerOpen(false);

  return (
    <NamespaceContext.Provider
      value={{
        namespaces,
        availableNamespaces,
        selectedNamespaces,
        setSelectedNamespaces,
        loading,
        error,
        isNamespacePickerOpen,
        openNamespacePicker,
        closeNamespacePicker
      }}
    >
      {children}
    </NamespaceContext.Provider>
  );
};

export const useNamespace = () => {
  const context = useContext(NamespaceContext);
  if (context === undefined) {
    throw new Error('useNamespace must be used within a NamespaceProvider');
  }
  return context;
};