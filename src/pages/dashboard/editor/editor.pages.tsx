import React, { useState, useEffect, useRef, useCallback } from 'react';
import { CustomMonacoEditor, SecurityReport, EditorDiff } from '@/components/custom';
import { Button } from '@/components/ui/button';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { Sun, Moon, Save, ArrowLeft, GripVertical, Wand2, Settings } from 'lucide-react';
import { toast } from '@/hooks/use-toast';
import { jsonToYaml, yamlToJson } from '@/utils/yaml';
import { createResourcePatch, ResourceChangedError } from '@/utils/resource-patch';
import { getPluralName } from '@/api/internal/discovery';
import { patchResource } from '@/api/internal/resources';
// import { chatStream } from '@/api/orchestrator.chat';
import { motion, AnimatePresence } from 'framer-motion';
import { scanConfig } from '@/api/scanner/security'; // Add this import
import { MisconfigurationReport } from '@/types/scanner/misconfiguration-report';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { useNavigate } from 'react-router-dom';
import { Blur } from '@/assets/icons';
import { useDrawer } from '@/contexts/useDrawer';
import { resourceToEnrichedSearchResult } from '@/utils/resource-to-enriched.utils';
import { useReconMode } from '@/contexts/useRecon';

interface AIEditorProps {
  // The resource data
  resourceData: any;
  // The namespace of the resource
  namespace: string;
  // The current cluster context
  currentContext: any;
  // Resource name
  resourceName: string;
  // API group (e.g., 'apps' for deployments, empty string for core resources)
  apiGroup?: string;
  // API version (defaults to 'v1')
  apiVersion?: string;
  // Name used in addresses (e.g., 'pods'). The cluster is asked when left out
  resourceType?: string;
  // Resource kind display name (e.g., 'Pod', 'Deployment')
  kind: string;
  // Given the cluster's copy after a save
  onSaved: (resource: any) => void;
  // Optional onBack handler
  onBack?: () => void;
}



const AIEditor: React.FC<AIEditorProps> = ({
  resourceData,
  namespace,
  currentContext,
  resourceName,
  apiGroup = '',
  apiVersion = 'v1',
  resourceType,
  onSaved,
  kind,
  onBack
}) => {
  const navigate = useNavigate();
  const { addResourceContext } = useDrawer();
  const { isReconMode } = useReconMode();
  // State for editor
  const [yamlContent, setYamlContent] = useState<string>('');
  const [originalContent, setOriginalContent] = useState<string>('');
  const [editorTheme, setEditorTheme] = useState<string>(() => {
    const cached = localStorage.getItem('editor_theme');
    return cached || 'github-dark';
  });
  const [isSaving, setIsSaving] = useState<boolean>(false);
  const [securityReport, setSecurityReport] = useState<MisconfigurationReport | null>(null);
  const [isScanning, setIsScanning] = useState<boolean>(false);

  const hasChanges = yamlContent !== originalContent;

  // State for sidebar visibility
  const [showSidebar, setShowSidebar] = useState<boolean>(false);


  // State for layout
  const [editorWidth, setEditorWidth] = useState<string>('100%');
  const isDragging = useRef<boolean>(false);
  const containerRef = useRef<HTMLDivElement | null>(null);
  const [isResizing, setIsResizing] = useState<boolean>(false);

  useEffect(() => {
    localStorage.setItem('editor_theme', editorTheme);
  }, [editorTheme]);

  const handleSecurityScan = async () => {
    if (!yamlContent) {
      toast({
        title: "Error",
        description: "No YAML content to scan",
        variant: "destructive",
      });
      return;
    }

    setIsScanning(true);
    try {
      const result = await scanConfig(yamlContent);
      setSecurityReport(result);
    } catch (error) {
      toast({
        title: "Error",
        description: "Failed to scan configuration",
        variant: "destructive",
      });
    } finally {
      setIsScanning(false);
    }
  };

  // Initialize YAML content
  useEffect(() => {
    if (resourceData) {
      const yaml = jsonToYaml(resourceData);
      setYamlContent(yaml);
      setOriginalContent(yaml);
    }
  }, [resourceData]);

  // Toggle editor theme
  const toggleTheme = () => {
    setEditorTheme(current => current === 'github-dark' ? 'github-light' : 'github-dark');
  };

  // Handle editor content change
  const handleEditorChange = (value: string | undefined) => {
    if (value !== undefined) {
      setYamlContent(value);
    }
  };

  // Handle save
  const handleSave = async () => {
    if (isReconMode) {
      toast({
        title: "Recon Mode",
        description: "This action can't be performed while recon mode is on. Disable recon mode to proceed.",
        variant: "recon"
      });
      return;
    }

    if (!currentContext?.name || !resourceName || !hasChanges) return;

    setIsSaving(true);
    try {
      // Send only what was edited, so the rest of the resource stays as it is
      const patch = createResourcePatch(yamlToJson(originalContent), yamlToJson(yamlContent));
      if (patch.length === 0) {
        toast({
          title: "Nothing to save",
          description: "Your edits don't change any settings that can be saved."
        });
        return;
      }

      const saved = await patchResource(
        currentContext.name,
        (resourceType || await getPluralName(currentContext.name, apiGroup, apiVersion, kind)) as any,
        resourceName,
        patch,
        {
          namespace,
          apiGroup,
          apiVersion
        }
      );

      toast({
        title: "Success",
        description: `${kind} updated successfully`,
        variant: "success"
      });

      // Carry on from the cluster's copy, which can differ from what was typed
      const savedYaml = jsonToYaml(saved);
      setYamlContent(savedYaml);
      setOriginalContent(savedYaml);
      onSaved(saved);
    } catch (error) {
      console.error(`Error saving ${kind}:`, error);
      if (error instanceof ResourceChangedError) {
        toast({
          title: `Not saved: this ${kind} has changed on the cluster`,
          description: "Copy your edits, reload, then try again.",
          variant: "destructive"
        });
        return;
      }
      toast({
        title: "Error",
        description: error instanceof Error ? error.message : `Failed to save ${kind}`,
        variant: "destructive"
      });
    } finally {
      setIsSaving(false);
    }
  };

  // Toggle assist sidebar
  const toggleAssist = useCallback(() => {
    const newShowSidebar = !showSidebar;
    setShowSidebar(newShowSidebar);

    // Adjust editor width when sidebar is toggled
    if (newShowSidebar) {
      setEditorWidth('60%');
    } else {
      setEditorWidth('100%');
    }
  }, [showSidebar]);

  // Handle adding resource context when code is selected
  const handleAddResourceContext = useCallback(() => {
    try {
      // Convert the current resourceData to EnrichedSearchResult format
      const resourceContext = resourceToEnrichedSearchResult(
        resourceData,
        kind,
        namespace ? true : false, // namespaced
        apiGroup,
        apiVersion
      );

      // Add to chat context and open drawer
      addResourceContext(resourceContext);

      // Show success toast
      toast({
        title: "Added to Chat",
        description: `${kind} "${resourceName}" has been added to chat context`
      });
    } catch (error) {
      console.error('Error adding resource to chat:', error);
      toast({
        title: "Error",
        description: "Failed to add resource to chat context",
        variant: "destructive"
      });
    }
  }, [resourceData, kind, namespace, apiGroup, apiVersion, resourceName, addResourceContext]);



  // Improved resizer logic with better hover handling
  const handleMouseDown = (e: React.MouseEvent<HTMLDivElement>) => {
    e.preventDefault();
    e.stopPropagation();
    isDragging.current = true;
    setIsResizing(true);
    document.addEventListener('mousemove', handleMouseMove);
    document.addEventListener('mouseup', handleMouseUp);
    // Prevent text selection while dragging
    document.body.style.userSelect = 'none';
  };

  const handleMouseMove = (e: MouseEvent) => {
    if (!isDragging.current || !containerRef.current) return;

    const container = containerRef.current;
    const containerRect = container.getBoundingClientRect();
    const newWidth = ((e.clientX - containerRect.left) / containerRect.width) * 100;

    // Limit the minimum and maximum widths
    if (newWidth >= 30 && newWidth <= 85) {
      setEditorWidth(`${newWidth}%`);
    }
  };

  const handleMouseUp = () => {
    isDragging.current = false;
    setIsResizing(false);
    document.removeEventListener('mousemove', handleMouseMove);
    document.removeEventListener('mouseup', handleMouseUp);
    document.body.style.userSelect = '';
  };

  // Keyboard shortcut for toggling assist panel (Cmd+B)
  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      // Check for Cmd+B (Mac) or Ctrl+B (Windows)
      if ((e.metaKey || e.ctrlKey) && e.key === 'b') {
        e.preventDefault();
        toggleAssist();
      }
    };

    window.addEventListener('keydown', handleKeyDown);
    return () => {
      window.removeEventListener('keydown', handleKeyDown);
    };
  }, [toggleAssist]);

  // Clean up event listeners
  useEffect(() => {
    return () => {
      document.removeEventListener('mousemove', handleMouseMove);
      document.removeEventListener('mouseup', handleMouseUp);
    };
  }, []);

  return (
    <div className="
          h-full w-full relative overflow-y-auto
          
          [&::-webkit-scrollbar]:w-1.5 
          [&::-webkit-scrollbar-track]:bg-transparent 
          [&::-webkit-scrollbar-thumb]:bg-gray-700/30 
          [&::-webkit-scrollbar-thumb]:rounded-full
          [&::-webkit-scrollbar-thumb:hover]:bg-gray-700/50
          flex flex-col overflow-hidden">
      {/* Header */}
      <div className="">
        <div className="mx-auto w-full py-2 flex justify-between items-center">
          {/* Back button or title */}
          <div>
            {onBack && (
              <Button variant="ghost" onClick={onBack} className="mr-2">
                <ArrowLeft className="h-4 w-4 mr-2" /> Back
              </Button>
            )}
            {hasChanges && <span className="text-sm text-amber-500">Unsaved changes</span>}
          </div>

          <div className="space-x-2">
            <Button
              variant={showSidebar ? "default" : "outline"}
              onClick={toggleAssist}
            // className="relative text-black dark:text-gray-300 bg-gray-50 hover:bg-gray-200 dark:hover:bg-gray-800"
            >
              <Wand2 className="h-4 w-4 mr-2" /> Assist
              <span className="text-xs opacity-70 ml-1">(⌘+B)</span>
            </Button>

            <Button
              onClick={handleSave}
              disabled={isSaving || !hasChanges}
              className={hasChanges ? "" : "text-black dark:text-gray-300 bg-gray-50 hover:bg-gray-200 dark:hover:bg-gray-800"}
            >
              {isSaving ? 'Saving...' : <><Save className="h-4 w-4 mr-2" /> Save</>}
            </Button>
          </div>
        </div>
      </div>

      {/* Main Content Area */}
      <div className="flex-1 flex relative overflow-hidden">
        <div ref={containerRef} className="flex w-full h-full">
          {/* Editor Container */}
          <motion.div
            style={{ width: editorWidth }}
            animate={{ width: editorWidth }}
            transition={{ duration: 0.3, ease: "easeInOut" }}
            className="flex flex-col h-full"
          >
            <div className="flex-1 overflow-auto">
              <div className={`h-full ${editorTheme.includes('dark') ? 'bg-[#1e1e1e] dark:bg-transparent' : 'bg-white'} border dark:border-gray-800 rounded-xl overflow-hidden`}>
                <div className={`${editorTheme.includes('dark') ? 'text-gray-200 border-gray-700' : 'text-gray-700 border-gray-200'} border-b px-4 py-0.5 flex justify-between items-center`}>
                  <span className='text-xs'>{resourceName} {hasChanges && '*'}</span>
                  <DropdownMenu>
                    <DropdownMenuTrigger asChild>
                      <button
                        className={`p-2 rounded-md ${editorTheme.includes('dark')
                          ? 'text-gray-400 hover:bg-gray-500/10'
                          : 'text-gray-600 hover:bg-gray-100'
                          }`}
                      >
                        <Blur />
                      </button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end" className='dark:bg-card/40 backdrop-blur-sm'>
                      {/* <DropdownMenuSeparator /> */}
                      <DropdownMenuItem onClick={() => navigate('/settings/appearance')}>
                        <Settings className="h-4 w-4 mr-2" />
                        More Themes
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                </div>
                <CustomMonacoEditor
                  value={yamlContent}
                  onChange={handleEditorChange}
                  theme={editorTheme}
                  onCodeSelection={handleAddResourceContext}
                  readOnly={isSaving}
                />
              </div>
            </div>
          </motion.div>

          {/* Resizer - Only shown when sidebar is visible */}
          <AnimatePresence>
            {showSidebar && (
              <motion.div
                initial={{ opacity: 0 }}
                animate={{ opacity: 1 }}
                exit={{ opacity: 0 }}
                transition={{ duration: 0.2 }}
                className={`
                  flex items-center justify-center
                  relative select-none z-10
                  w-5 flex-shrink-0 cursor-col-resize
                  ${isResizing ? 'bg-blue-100 dark:bg-blue-900/30' : 'hover:bg-gray-100 dark:hover:bg-gray-800/30'}
                  transition-colors duration-150
                `}
                onMouseDown={handleMouseDown}
              >
                <div className={`
                  h-8 w-1 rounded-full
                  ${isResizing ? 'bg-blue-400 dark:bg-blue-600' : 'bg-gray-300 dark:bg-gray-700'}
                  transition-colors duration-150
                `}></div>
              </motion.div>
            )}
          </AnimatePresence>

          {/* Right Panel - Only shown when sidebar is visible */}
          <AnimatePresence>
            {showSidebar && (
              <motion.div
                initial={{ width: 0, opacity: 0 }}
                animate={{ width: "40%", opacity: 1 }}
                exit={{ width: 0, opacity: 0 }}
                transition={{ duration: 0.3, ease: "easeInOut" }}
                className="border-l border-gray-200 dark:border-gray-900 h-full flex-grow overflow-hidden"
              >
                <div className="p-4 h-full w-full">
                  <Tabs defaultValue="chat" className="w-full h-full">
                    <TabsList className="mb-4 w-full">
                      <TabsTrigger value="chat" className="flex-1">Chat</TabsTrigger>
                      <TabsTrigger value="security" className="flex-1">Security</TabsTrigger>
                      <TabsTrigger value="diff" className="flex-1">Diff</TabsTrigger>
                      <TabsTrigger value="history" className="flex-1">History</TabsTrigger>
                    </TabsList>

                    {/* Chat Panel - Now handled by main right drawer */}
                    <TabsContent value="chat" className="h-[78vh] w-full">
                      <div className="bg-gray-100 dark:bg-transparent border border-gray-300 dark:border-gray-700 rounded-lg p-6 h-full w-full flex items-center justify-center">
                        <div className="text-center">
                          <Wand2 className="h-12 w-12 text-gray-400 mx-auto mb-4" />
                          <h3 className="text-lg font-medium text-gray-800 dark:text-gray-200">AI Assistant</h3>
                          <p className="text-gray-500 dark:text-gray-400 mt-2">Use Cmd+L to open the main AI assistant, or select code and use Cmd+K to ask about it</p>
                        </div>
                      </div>
                    </TabsContent>

                    {/* Placeholder for other tabs */}
                    <TabsContent value="security" className="h-[78vh] w-full">
                      <SecurityReport
                        yamlContent={yamlContent}
                        report={securityReport}
                        isScanning={isScanning}
                        onScan={handleSecurityScan}
                      />
                    </TabsContent>

                    <TabsContent value="diff" className="h-[calc(100%-56px)] w-full">
                      {/* <div className="bg-gray-100 dark:bg-gray-900/30 border border-gray-300 dark:border-gray-700 rounded-lg p-6 h-full w-full flex items-center justify-center">
                        <p className="text-gray-500 dark:text-gray-400">Diff feature coming soon</p>
                      </div> */}
                      <EditorDiff
                        originalContent={originalContent}
                        currentContent={yamlContent}
                      />
                    </TabsContent>

                    <TabsContent value="history" className="h-[calc(100%-56px)] w-full">
                      <div className="bg-gray-100 dark:bg-gray-900/30 border border-gray-300 dark:border-gray-700 rounded-lg p-6 h-full w-full flex items-center justify-center">
                        <p className="text-gray-500 dark:text-gray-400">History feature coming soon</p>
                      </div>
                    </TabsContent>
                  </Tabs>
                </div>
              </motion.div>
            )}
          </AnimatePresence>
        </div>
      </div>
    </div>
  );
};

export default AIEditor;