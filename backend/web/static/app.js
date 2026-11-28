(() => {
    let logEventSource = null;
    let allFiles = [];

    function switchTab(tabId) {
        document.querySelectorAll('.content-section').forEach(el => {
            el.style.display = 'none';
        });
        document.querySelectorAll('.nav-link').forEach(link => {
            link.classList.toggle('active', link.dataset.tab === tabId);
        });
        const target = document.getElementById(tabId);
        if (target) {
            target.style.display = 'block';
        }
        if (tabId === 'settings-section') {
            loadSettings();
        }
    }

    function initLogs() {
        if (logEventSource) return;
        logEventSource = new EventSource('/api/logs');
        const consoleDiv = document.getElementById('log-console');
        logEventSource.onmessage = event => {
            consoleDiv.textContent += event.data + '\n';
            if (consoleDiv.textContent.length > 100000) {
                consoleDiv.textContent = consoleDiv.textContent.slice(-50000);
            }
            const isNearBottom = consoleDiv.scrollHeight - consoleDiv.clientHeight <= consoleDiv.scrollTop + 50;
            if (isNearBottom) {
                consoleDiv.scrollTop = consoleDiv.scrollHeight;
            }
        };
    }

    function createTag(text, isSidecar) {
        const span = document.createElement('span');
        span.className = isSidecar ? 'hdr-tag sidecar' : 'hdr-tag';
        span.textContent = text;
        return span;
    }

    function renderFiles(files) {
        const list = document.getElementById('file-list');
        list.textContent = '';

        if (!files || files.length === 0) {
            const empty = document.createElement('div');
            empty.className = 'empty-state';
            empty.textContent = 'No media files found.';
            list.appendChild(empty);
            return;
        }

        const fragment = document.createDocumentFragment();
        files.forEach(file => {
            const item = document.createElement('div');
            item.className = 'file-item';

            const info = document.createElement('div');
            info.className = 'file-info';

            const nameRow = document.createElement('div');
            nameRow.className = 'file-name';
            nameRow.appendChild(document.createTextNode(file.name + ' '));
            if (file.hdr_type) {
                nameRow.appendChild(createTag(file.hdr_type, false));
            }
            if (file.subtitle_url) {
                nameRow.appendChild(createTag('CC', true));
            }
            if (file.audio_url) {
                nameRow.appendChild(createTag('External Audio', true));
            }
            info.appendChild(nameRow);

            const actions = document.createElement('div');
            actions.className = 'actions';

            const browserBtn = document.createElement('button');
            browserBtn.type = 'button';
            browserBtn.className = 'btn-browser';
            browserBtn.textContent = '▶ Browser';
            browserBtn.addEventListener('click', () => playInBrowser(file.url));

            const tvBtn = document.createElement('button');
            tvBtn.type = 'button';
            tvBtn.className = 'btn-tv';
            tvBtn.textContent = '📺 TV';
            tvBtn.addEventListener('click', () =>
                playOnTV(file.url, file.subtitle_url || null, file.hdr_type || null, file.audio_url || null)
            );

            actions.appendChild(browserBtn);
            actions.appendChild(tvBtn);

            item.appendChild(info);
            item.appendChild(actions);
            fragment.appendChild(item);
        });

        list.appendChild(fragment);
    }

    async function loadFiles() {
        try {
            const response = await fetch('/api/files');
            if (!response.ok) throw new Error('HTTP ' + response.status);
            allFiles = await response.json();
            applySearchFilter();
        } catch (e) {
            document.getElementById('file-list').textContent = 'Failed to load media files.';
        }
    }

    function applySearchFilter() {
        const query = (document.getElementById('file-search').value || '').trim().toLowerCase();
        if (!query) {
            renderFiles(allFiles);
            return;
        }
        const filtered = allFiles.filter(file =>
            (file.name || '').toLowerCase().includes(query) ||
            (file.hdr_type || '').toLowerCase().includes(query)
        );
        renderFiles(filtered);
    }

    async function loadSettings() {
        try {
            const res = await fetch('/api/config');
            const data = await res.json();
            document.getElementById('cfg-tv-ip').value = data.tv_ip || '';
            document.getElementById('cfg-hide-folders').value = data.hide_folders || '';
            document.getElementById('cfg-adb-install').value = data.adb_install || 'no';
            document.getElementById('cfg-logcat').value = data.logcat || 'no';
            document.getElementById('cfg-logcat-media').value = data.logcat_media || 'no';
            document.getElementById('cfg-logcat-hdmi').value = data.logcat_hdmi || 'no';
            document.getElementById('cfg-show-toasts').value = data.show_toasts || 'yes';
            document.getElementById('cfg-fallback').value = data.fallback || 'yes';
            document.getElementById('cfg-dvforce').value = data.dvforce || 'yes';
            document.getElementById('cfg-tunneling').value = data.tunneling || 'no';
            document.getElementById('cfg-subtitles').value = data.subtitles || 'always';
            document.getElementById('cfg-hdmi-check').value = data.hdmi_check || 'no';
            document.getElementById('cfg-hdmi-check-ip').value = data.hdmi_check_ip || '';
        } catch (e) {
            alert('Failed to load settings.');
        }
    }

    async function saveSettings(e) {
        e.preventDefault();
        const payload = {
            tv_ip: document.getElementById('cfg-tv-ip').value.trim(),
            hide_folders: document.getElementById('cfg-hide-folders').value.trim(),
            adb_install: document.getElementById('cfg-adb-install').value,
            logcat: document.getElementById('cfg-logcat').value,
            logcat_media: document.getElementById('cfg-logcat-media').value,
            logcat_hdmi: document.getElementById('cfg-logcat-hdmi').value,
            show_toasts: document.getElementById('cfg-show-toasts').value,
            fallback: document.getElementById('cfg-fallback').value,
            dvforce: document.getElementById('cfg-dvforce').value,
            tunneling: document.getElementById('cfg-tunneling').value,
            subtitles: document.getElementById('cfg-subtitles').value,
            hdmi_check: document.getElementById('cfg-hdmi-check').value,
            hdmi_check_ip: document.getElementById('cfg-hdmi-check-ip').value.trim()
        };

        try {
            const res = await fetch('/api/config', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify(payload)
            });
            if (!res.ok) throw new Error('HTTP ' + res.status);
            alert('Settings saved successfully! ADB Manager is restarting automatically.');
        } catch (err) {
            alert('Failed to save settings.');
        }
    }

    function playInBrowser(url) {
        if (!url) return;
        const modal = document.getElementById('player-modal');
        const player = document.getElementById('video-player');
        player.src = url;
        modal.style.display = 'flex';
        player.play();
    }

    async function playOnTV(url, subUrl, hdrType, audioUrl) {
        if (!url) return;
        try {
            const params = new URLSearchParams({ url });
            if (subUrl) params.set('sub', subUrl);
            if (hdrType) params.set('hdr', hdrType);
            if (audioUrl) params.set('audio', audioUrl);

            const res = await fetch('/api/play_on_tv?' + params.toString());
            if (!res.ok) {
                alert('Failed to send to TV. Ensure TV is on and the DirectStreamer app is open.');
            }
        } catch (e) {
            alert('Network error while communicating with backend.');
        }
    }

    function closePlayerModal() {
        const modal = document.getElementById('player-modal');
        const player = document.getElementById('video-player');
        player.pause();
        player.src = '';
        modal.style.display = 'none';
    }

    document.querySelectorAll('.nav-link').forEach(link => {
        link.addEventListener('click', e => {
            e.preventDefault();
            switchTab(link.dataset.tab);
        });
    });

    document.getElementById('file-search').addEventListener('input', applySearchFilter);
    document.getElementById('config-form').addEventListener('submit', saveSettings);
    document.getElementById('close-modal').addEventListener('click', closePlayerModal);

    document.getElementById('btn-play-url-browser').addEventListener('click', () => {
        playInBrowser(document.getElementById('play-url-input').value.trim());
    });
    document.getElementById('btn-play-url-tv').addEventListener('click', () => {
        playOnTV(document.getElementById('play-url-input').value.trim(), null, null, null);
    });

    initLogs();
    switchTab('file-list-section');
    loadFiles();
})();
