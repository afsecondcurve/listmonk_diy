import { t } from '../../labels';
import React from 'react';

import {
  Box, Drawer, IconButton, Tab, Tabs, useMediaQuery,
} from '@mui/material';

import { CloseOutlined } from '@mui/icons-material';
import { toggleInspectorDrawerOpen, setSidebarTab, useInspectorDrawerOpen, useSelectedSidebarTab } from '../../documents/editor/EditorContext';

import ConfigurationPanel from './ConfigurationPanel';
import StylesPanel from './StylesPanel';

export const INSPECTOR_DRAWER_WIDTH = 320;

export default function InspectorDrawer() {
  const compact = useMediaQuery('(max-width: 700px)');
  const selectedSidebarTab = useSelectedSidebarTab();
  const inspectorDrawerOpen = useInspectorDrawerOpen();

  const renderCurrentSidebarPanel = () => {
    switch (selectedSidebarTab) {
      case 'block-configuration':
        return <ConfigurationPanel />;
      case 'styles':
        return <StylesPanel />;
    }
  };

  return (
    <Drawer
      variant={compact ? 'temporary' : 'persistent'}
      onClose={toggleInspectorDrawerOpen}
      anchor="right"
      className="sidebar"
      open={inspectorDrawerOpen}
      sx={{
        width: inspectorDrawerOpen ? INSPECTOR_DRAWER_WIDTH : 0,
      }}
      PaperProps={{ sx: { position: 'absolute', width: INSPECTOR_DRAWER_WIDTH, maxWidth: '100%' } }}
    >
      <Box sx={{
        width: '100%', display: 'flex', alignItems: 'center', justifyContent: 'space-between', height: 49, borderBottom: 1, borderColor: 'divider',
      }}
      >
        <Box px={2}>
          <Tabs value={selectedSidebarTab} onChange={(_, v) => setSidebarTab(v)}>
            <Tab value="styles" label={t('styles')} />
            <Tab value="block-configuration" label={t('inspect')} />
          </Tabs>
        </Box>
        {compact && <IconButton onClick={toggleInspectorDrawerOpen} aria-label={t('closePanel')}><CloseOutlined /></IconButton>}
      </Box>
      <Box sx={{ width: '100%', height: 'calc(100% - 49px)', overflow: 'auto' }}>
        {renderCurrentSidebarPanel()}
      </Box>
    </Drawer>
  );
}
