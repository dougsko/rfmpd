// ============ MODEM73 SETTINGS PANEL ============

let modemPanelWired = false;

async function loadModemPanel() {
    const networkEl = document.getElementById('modem73-settings');
    if (!networkEl) return;

    // Load presets
    setupPresetButtons();

    // Load audio devices
    try {
        const devices = await apiCall('/system/audio-devices');
        const sel = document.getElementById('cfg-modem73-device');
        if (sel) {
            sel.innerHTML = '';
            (devices.devices || []).forEach(d => {
                const opt = document.createElement('option');
                opt.value = d.id;
                opt.textContent = `${d.name} (${d.id})`;
                sel.appendChild(opt);
            });
            sel.innerHTML += '<option value="manual">--- Enter manually ---</option>';
        }
    } catch (e) {
        // Fallback: just leave empty
    }

    // Load serial ports
    try {
        const ports = await apiCall('/system/serial-ports');
        const sel = document.getElementById('cfg-modem73-hamlib-device');
        if (sel) {
            sel.innerHTML = '';
            (ports.ports || []).forEach(p => {
                const opt = document.createElement('option');
                opt.value = p.id;
                opt.textContent = p.name;
                sel.appendChild(opt);
            });
        }
    } catch (e) { /* ignore */ }

    // Load rig models
    try {
        const models = await apiCall('/system/rig-models');
        const sel = document.getElementById('cfg-modem73-hamlib-model');
        if (sel) {
            sel.innerHTML = '';
            (models.models || []).forEach(m => {
                const opt = document.createElement('option');
                opt.value = m.model;
                opt.textContent = `${m.model} ${m.name} ${m.mfg ? '(' + m.mfg + ')' : ''}`;
                sel.appendChild(opt);
            }
        }
    } catch (e) { /* ignore */ }

    // Wire up modem controls (one-time)
    if (!modemPanelWired) {
        document.getElementById('cfg-modem-type').addEventListener('change', (e) => {
            const showModem73 = e.target.value === 'modem73';
            document.getElementById('modem73-settings').style.display = showModem73 ? 'block' : 'none';
            updateModem73Preview();
        });

        const pttSel = document.getElementById('cfg-modem73-ptt');
        pttSel.addEventListener('change', (e) => {
            document.getElementById('modem73-rigctl-fields').style.display =
                e.target.value === 'rigctl' ? 'block' : 'none';
            document.getElementById('modem73-hamlib-fields').style.display =
                e.target.value === 'hamlib' ? 'block' : 'none';
            updateModem73Preview();
        };

        const audioSel = document.getElementById('cfg-modem73-device');
        audioSel.addEventListener('change', () => {
            const manual = document.getElementById('cfg-modem73-device-manual');
            if (audioSel.value === 'manual') {
                manual.disabled = false;
                manual.focus();
            } else {
                manual.disabled = true;
            }
            updateModem73Preview();
        };

        document.getElementById('cfg-modem73-device-manual').addEventListener('input', updateModem73Preview);
        document.getElementById('modem73-refresh-audio').addEventListener('click', loadModemPanel);

        // rigctl probe
        document.getElementById('modem73-probe-rigctl').addEventListener('click', async () => {
            const probeResult = document.getElementById('modem73-probe-result');
            probeResult.textContent = 'Probing...';
            try {
                const probe = await apiCall('/system/rig-probe');
                probeResult.textContent = probe.reachable
                    ? `Rigctl reachable on ports: ${probe.ports.join(', ')}`
                    : 'Rigctl not reachable';
                probeResult.className = probe.reachable ? 'settings-hint ok' : 'settings-hint error';
            } catch (e) {
                probeResult.textContent = 'Probe failed: ' + e.message;
                probeResult.className = 'settings-hint error';
            }
        });

        // Wire up all preview inputs
        document.querySelectorAll('#modem73-settings input, #modem73-settings select, #modem73-settings textarea').forEach(el => {
            el.addEventListener('input', updateModem73Preview);
            el.addEventListener('change', updateModem73Preview);
        }

        modemPanelWired = true;
    }

    updateModem73Preview();
}

function setupPresetButtons() {
    const hawkBtn = document.getElementById('preset-hawk');
    const warioBtn = document.getElementById('preset-wario');
    const minimalBtn = document.getElementById('preset-minimal');

    if (hawkBtn) hawkBtn.onclick = () => {
        document.getElementById('cfg-modem73-host').value = '127.0.0.1';
        document.getElementById('cfg-modem73-port').value = '8001';
        document.getElementById('cfg-modem73-ptt').value = 'hamlib';
        document.getElementById('cfg-modem73-device-manual').value = 'plughw:Transceiver,0';
        document.getElementById('cfg-modem73-hamlib-model').value = '2028';
        document.getElementById('cfg-modem73-hamlib-device').value = 'ttyACM0';
        document.getElementById('cfg-modem73-hamlib-baud').value = '0';
        document.getElementById('cfg-modem73-headless').checked = true;
        updateModem73Preview();
    };

    if (warioBtn) warioBtn.onclick = () => {
        document.getElementById('cfg-modem73-host').value = '127.0.0.1';
        document.getElementById('cfg-modem73-port').value = '8001';
        document.getElementById('cfg-modem73-ptt').value = 'rigctl';
        document.getElementById('cfg-modem73-rigctl-host').value = 'localhost';
        document.getElementById('cfg-modem73-rigctl-port').value = '4533';
        document.getElementById('cfg-modem73-device-manual').value = 'plughw:0,0';
        document.getElementById('cfg-modem73-headless').checked = true;
        updateModem73Preview();
    };

    if (minimalBtn) minimalBtn.onclick = () => {
        document.getElementById('cfg-modem73-port').value = '8001';
        document.getElementById('cfg-modem73-device-manual').value = '';
        document.getElementById('cfg-modem73-extra').value = '';
        document.getElementById('cfg-modem73-headless').checked = true;
        updateModem73Preview();
    };
}

function updateModem73Preview() {
    const modemType = document.getElementById('cfg-modem-type').value;
    const host = document.getElementById('cfg-modem73-host').value || '127.0.0.1';
    const port = document.getElementById('cfg-modem73-port').value || '8001';
    const callsign = document.getElementById('cfg-callsign').value || 'K3DEP';
    const deviceManual = document.getElementById('cfg-modem73-device-manual');
    const deviceSel = document.getElementById('cfg-modem73-device');
    const device = (deviceManual.disabled ? deviceSel.value : deviceManual.value) || '';
    const pttSel = document.getElementById('cfg-modem73-ptt').value;
    const headless = document.getElementById('cfg-modem73-headless').checked ? '--headless' : '';
    const extra = document.getElementById('cfg-modem73-extra').value.trim();

    if (modemType !== 'modem73') {
        document.getElementById('cfg-modem73-cli-preview').value = '(Direwolf active — no modem73 command)';
        return;
    }

    const parts = [`~/bin/modem73-${process.platform === 'linux' ? 'amd64' : 'amd64'}`];

    parts.push(`--callsign ${callsign}`);
    parts.push(`-p ${port}`);

    if (device) parts.push(`--device ${device}`);

    if (pttSel === 'rigctl') {
        const rigHost = document.getElementById('cfg-modem73-rigctl-host').value || 'localhost';
        const rigPort = document.getElementById('cfg-modem73-rigctl-port').value || '4532';
        parts.push(`--rigctl ${rigHost}:${rigPort}`);
    } else if (pttSel === 'hamlib') {
        const model = document.getElementById('cfg-modem73-hamlib-model').value;
        const dev = document.getElementById('cfg-modem73-hamlib-device').value;
        const baud = document.getElementById('cfg-modem73-hamlib-baud').value || '0';
        if (model) parts.push(`--ptt hamlib --hamlib-model ${model}`);
        if (dev) parts.push(`--hamlib-device ${dev}`);
        if (baud && baud !== '0') parts.push(`--hamlib-baud ${baud}`);
    }

    if (headless) parts.push(headless);
    if (extra) parts.push(extra);

    document.getElementById('cfg-modem73-cli-preview').value = parts.join(' ');
}

function setupPresetButtons() {
    const hawkBtn = document.getElementById('preset-hawk');
    const warioBtn = document.getElementById('preset-wario');
    const minimalBtn = document.getElementById('preset-minimal');

    if (hawkBtn) hawkBtn.onclick = () => {
        document.getElementById('cfg-modem73-host').value = '127.0.0.1';
        document.getElementById('cfg-modem73-port').value = '8001';
        document.getElementById('cfg-modem73-ptt').value = 'hamlib';
        document.getElementById('cfg-modem73-device-manual').value = 'plughw:Transceiver,0';
        document.getElementById('cfg-modem73-hamlib-model').value = '2028';
        document.getElementById('cfg-modem73-hamlib-device').value = 'ttyACM0';
        document.getElementById('cfg-modem73-hamlib-baud').value = '0';
        document.getElementById('cfg-modem73-headless').checked = true;
        updateModem73Preview();
    };

    if (warioBtn) warioBtn.onclick = () => {
        document.getElementById('cfg-modem73-host').value = '127.0.0.1';
        document.getElementById('cfg-modem73-port').value = '8001';
        document.getElementById('cfg-modem73-ptt').value = 'rigctl';
        document.getElementById('cfg-modem73-rigctl-host').value = 'localhost';
        document.getElementById('cfg-modem73-rigctl-port').value = '4533';
        document.getElementById('cfg-modem73-device-manual').value = 'plughw:0,0';
        document.getElementById('cfg-modem73-headless').checked = true;
        updateModem73Preview();
    };

    if (minimalBtn) minimalBtn.onclick = () => {
        document.getElementById('cfg-modem73-port').value = '8001';
        document.getElementById('cfg-modem73-device-manual').value = '';
        document.getElementById('cfg-modem73-extra').value = '';
        document.getElementById('cfg-modem73-headless').checked = true;
        updateModem73Preview();
    };
}

function updateModem73Preview() {
    const modemType = document.getElementById('cfg-modem-type').value;
    const host = document.getElementById('cfg-modem73-host').value || '127.0.0.1';
    const port = document.getElementById('cfg-modem73-port').value || '8001';
    const callsign = document.getElementById('cfg-callsign').value || 'K3DEP';
    const deviceManual = document.getElementById('cfg-modem73-device-manual');
    const deviceSel = document.getElementById('cfg-modem73-device');
    const device = (deviceManual.disabled ? deviceSel.value : deviceManual.value) || '';
    const pttSel = document.getElementById('cfg-modem73-ptt').value;
    const headless = document.getElementById('cfg-modem73-headless').checked ? '--headless' : '';
    const extra = document.getElementById('cfg-modem73-extra').value.trim();

    if (modemType !== 'modem73') {
        document.getElementById('cfg-modem73-cli-preview').value = '(Direwolf active — no modem73 command)';
        return;
    }

    const parts = [`~/bin/modem73-${process.platform === 'linux' ? 'amd64' : 'amd64'}`];

    parts.push(`--callsign ${callsign}`);
    parts.push(`-p ${port}`);

    if (device) parts.push(`--device ${device}`);

    if (pttSel === 'rigctl') {
        const rigHost = document.getElementById('cfg-modem73-rigctl-host').value || 'localhost';
        const rigPort = document.getElementById('cfg-modem73-rigctl-port').value || '4532';
        parts.push(`--rigctl ${rigHost}:${rigPort}`);
    } else if (pttSel === 'hamlib') {
        const model = document.getElementById('cfg-modem73-hamlib-model').value;
        const dev = document.getElementById('cfg-modem73-hamlib-device').value;
        const baud = document.getElementById('cfg-modem73-hamlib-baud').value || '0';
        if (model) parts.push(`--ptt hamlib --hamlib-model ${model}`);
        if (dev) parts.push(`--hamlib-device ${dev}`);
        if (baud && baud !== '0') parts.push(`--hamlib-baud ${baud}`);
    }

    if (headless) parts.push(headless);
    if (extra) parts.push(extra);

    document.getElementById('cfg-modem73-cli-preview').value = parts.join(' ');
}