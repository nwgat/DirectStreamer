(() => {
    let logEventSource = null;
    let allFiles = [];
    // Poster thumbnail widths (px); 0 = original. Overridden by /api/config.
    const thumbWidths = { poster: 400, list: 120 };

    function parseThumbWidth(raw, fallback) {
        const n = parseInt(raw, 10);
        return Number.isFinite(n) && n >= 0 ? Math.min(n, 1280) : fallback;
    }

    function applyThumbConfig(data) {
        thumbWidths.poster = parseThumbWidth(data.thumb_poster_width, 400);
        thumbWidths.list = parseThumbWidth(data.thumb_list_width, 120);
    }

    // Request a server-downscaled poster (backend ?w= thumbnails).
    function thumbUrl(url, width) {
        if (!width || /^https?:\/\//i.test(url)) return url;
        return url + (url.includes('?') ? '&' : '?') + 'w=' + width;
    }

    // Persistent browser poster cache (IndexedDB + in-memory blob URLs).
    // Works on plain HTTP LAN origins (unlike Cache API / Service Workers)
    // and survives Ctrl+R reloads and new tabs without hitting the server.
    const POSTER_CACHE_DB = 'ds_poster_cache';
    const POSTER_CACHE_STORE = 'posters';
    const POSTER_CACHE_TTL_MS = 7 * 24 * 60 * 60 * 1000;
    const posterObjectUrls = new Map();
    const posterInflight = new Map();
    let posterDbPromise = null;

    function isCacheablePosterUrl(url) {
        if (!url) return false;
        try {
            const parsed = new URL(url, window.location.origin);
            return /^\/(poster|custom-poster|stream)\//.test(parsed.pathname);
        } catch (e) {
            return false;
        }
    }

    function isVersionedPosterUrl(url) {
        try {
            const parsed = new URL(url, window.location.origin);
            return parsed.searchParams.has('v');
        } catch (e) {
            return false;
        }
    }

    function openPosterDb() {
        if (posterDbPromise) return posterDbPromise;
        if (!window.indexedDB) {
            posterDbPromise = Promise.resolve(null);
            return posterDbPromise;
        }
        posterDbPromise = new Promise(resolve => {
            try {
                const req = indexedDB.open(POSTER_CACHE_DB, 1);
                req.onupgradeneeded = () => {
                    const db = req.result;
                    if (!db.objectStoreNames.contains(POSTER_CACHE_STORE)) {
                        db.createObjectStore(POSTER_CACHE_STORE);
                    }
                };
                req.onsuccess = () => resolve(req.result);
                req.onerror = () => resolve(null);
            } catch (e) {
                resolve(null);
            }
        });
        return posterDbPromise;
    }

    function readPosterFromDb(url) {
        return openPosterDb().then(db => {
            if (!db) return null;
            return new Promise(resolve => {
                try {
                    const tx = db.transaction(POSTER_CACHE_STORE, 'readonly');
                    const req = tx.objectStore(POSTER_CACHE_STORE).get(url);
                    req.onsuccess = () => resolve(req.result || null);
                    req.onerror = () => resolve(null);
                } catch (e) {
                    resolve(null);
                }
            });
        });
    }

    function writePosterToDb(url, blob) {
        openPosterDb().then(db => {
            if (!db) return;
            try {
                const tx = db.transaction(POSTER_CACHE_STORE, 'readwrite');
                tx.objectStore(POSTER_CACHE_STORE).put({ blob, ts: Date.now() }, url);
            } catch (e) {
            }
        });
    }

    function resolveCachedPosterUrl(url) {
        if (posterObjectUrls.has(url)) {
            return Promise.resolve(posterObjectUrls.get(url));
        }
        if (posterInflight.has(url)) {
            return posterInflight.get(url);
        }
        const task = (async () => {
            const entry = await readPosterFromDb(url);
            if (entry && entry.blob) {
                const fresh = isVersionedPosterUrl(url) || (Date.now() - (entry.ts || 0) < POSTER_CACHE_TTL_MS);
                if (fresh) {
                    const objUrl = URL.createObjectURL(entry.blob);
                    posterObjectUrls.set(url, objUrl);
                    return objUrl;
                }
            }
            const res = await fetch(url);
            if (!res.ok) throw new Error('HTTP ' + res.status);
            const blob = await res.blob();
            writePosterToDb(url, blob);
            const objUrl = URL.createObjectURL(blob);
            posterObjectUrls.set(url, objUrl);
            return objUrl;
        })().finally(() => {
            posterInflight.delete(url);
        });
        posterInflight.set(url, task);
        return task;
    }

    function setPosterSrc(img, url) {
        img.dataset.posterUrl = url || '';
        if (!url) return;
        if (!isCacheablePosterUrl(url)) {
            img.src = url;
            return;
        }
        if (posterObjectUrls.has(url)) {
            img.src = posterObjectUrls.get(url);
            return;
        }
        resolveCachedPosterUrl(url)
            .then(objUrl => {
                if (img.dataset.posterUrl === url) {
                    img.src = objUrl;
                }
            })
            .catch(() => {
                if (img.dataset.posterUrl === url) {
                    img.src = url;
                }
            });
    }

    let currentViewMode = localStorage.getItem('ds_view_mode') === 'poster' ? 'poster' : 'list';

    function updateViewModeButton() {
        const btn = document.getElementById('btn-view-mode');
        if (!btn) return;
        btn.textContent = currentViewMode === 'poster' ? '☰ List Mode' : '🖼 Poster Mode';
    }

    function normalizeSortMode(mode) {
        const m = String(mode || '').toLowerCase();
        if (m === 'release' || m === 'alpha') return m;
        return 'recent';
    }

    let currentSortMode = normalizeSortMode(localStorage.getItem('ds_sort_mode'));

    function updateSortModeControl() {
        const sel = document.getElementById('file-sort');
        if (sel) sel.value = currentSortMode;
    }

    function setSortMode(mode, persistLocal) {
        currentSortMode = normalizeSortMode(mode);
        if (persistLocal) {
            localStorage.setItem('ds_sort_mode', currentSortMode);
        }
        updateSortModeControl();
        applySearchFilter();
    }

    function fileSortKey(file) {
        if (file && file.title) return String(file.title).toLowerCase();
        return stripExtension((file && file.name) || '').toLowerCase();
    }

    function sortFiles(files, mode) {
        const list = Array.isArray(files) ? files.slice() : [];
        const target = normalizeSortMode(mode);
        list.sort((a, b) => {
            if (target === 'alpha') {
                const cmp = fileSortKey(a).localeCompare(fileSortKey(b));
                if (cmp !== 0) return cmp;
                return (b.mod_time || 0) - (a.mod_time || 0);
            }
            if (target === 'release') {
                const ya = Number(a.year) || 0;
                const yb = Number(b.year) || 0;
                if (ya !== yb) {
                    if (ya === 0) return 1;
                    if (yb === 0) return -1;
                    return yb - ya;
                }
                const cmp = fileSortKey(a).localeCompare(fileSortKey(b));
                if (cmp !== 0) return cmp;
                return (b.mod_time || 0) - (a.mod_time || 0);
            }
            const mtDiff = (b.mod_time || 0) - (a.mod_time || 0);
            if (mtDiff !== 0) return mtDiff;
            return fileSortKey(a).localeCompare(fileSortKey(b));
        });
        return list;
    }

    function setViewMode(mode, persistLocal) {
        currentViewMode = mode === 'poster' ? 'poster' : 'list';
        if (persistLocal) {
            localStorage.setItem('ds_view_mode', currentViewMode);
        }
        updateViewModeButton();
        applySearchFilter();
    }

    function switchTab(tabId) {
        if (tabId !== 'edit-section') {
            clearActivePosterTarget();
        }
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
        } else if (tabId === 'edit-section') {
            applyEditSearchFilter();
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

    let currentEncAudio = 'no';
    let currentDemoMode = 'no';

    // Blender Studio open movies (https://studio.blender.org/films/) used when demo_mode is "yes".
    const DEMO_FILES = [
        { title: 'Wing It!', name: 'Wing It! (2023)', year: 2023, youtubeId: 'u9lj-c29dxI', poster: 'https://studio.blender.org/files/public/thumbnail/5a/7f/5a7f8d34e775b6697359b0b346768b00_s.webp' },
        { title: 'Charge', name: 'Charge (2022)', year: 2022, youtubeId: 'UXqq0ZvbOnk', poster: 'https://studio.blender.org/files/public/thumbnail/b5/70/b570f74834b1285d3c7d3b0d2931312f_s.webp' },
        { title: 'Sprite Fright', name: 'Sprite Fright (2021)', year: 2021, youtubeId: '_cMxraX_5RE', poster: 'https://studio.blender.org/files/public/thumbnail/0e/ba/0ebafd023db8012c9cf45729aae3f0a3_s.webp' },
        { title: 'Coffee Run', name: 'Coffee Run (2020)', year: 2020, youtubeId: 'PVGeM40dABA', poster: 'https://studio.blender.org/files/public/thumbnail/e1/61/e16126cd776e07cb2df9984884302271_s.webp' },
        { title: 'Spring', name: 'Spring (2019)', year: 2019, youtubeId: 'WhWc3b3KhnY', poster: 'https://studio.blender.org/files/public/thumbnail/b8/49/b84972d44b98524e033df9f2cb031c9d_s.webp' },
        { title: 'Hero', name: 'Hero (2018)', year: 2018, youtubeId: 'pKmSdY56VtY', poster: 'https://studio.blender.org/files/public/thumbnail/47/87/4787fcf7db77c2c751fb052d8313f9df_s.webp' },
        { title: 'Agent 327: Operation Barbershop', name: 'Agent 327: Operation Barbershop (2017)', year: 2017, youtubeId: 'mN0zPOpADL4', poster: 'https://studio.blender.org/files/public/thumbnail/9c/6c/9c6c0e494cc2603ec7c67c5ef8cf3e24_s.webp' },
        { title: 'Caminandes: Llamigos', name: 'Caminandes: Llamigos (2016)', year: 2016, youtubeId: 'SkVqJ1SGeL0', poster: 'https://studio.blender.org/files/public/thumbnail/fe/e4/fee4b4ac994a3876e7fd952988d9ccb9_s.webp' },
        { title: 'Cosmos Laundromat', name: 'Cosmos Laundromat (2015)', year: 2015, youtubeId: 'Y-rmzh0PI3c', poster: 'https://studio.blender.org/files/public/thumbnail/94/55/94559f6e2562bfc8498072adcfa56dfa_s.webp' },
        { title: 'Caminandes: Gran Dillama', name: 'Caminandes: Gran Dillama (2013)', year: 2013, youtubeId: 'Z4C82eyhwgU', poster: 'https://studio.blender.org/files/public/thumbnail/68/96/68965b9b766cc7b45a50479bc622201e_s.webp' },
        { title: 'Tears of Steel', name: 'Tears of Steel (2012)', year: 2012, youtubeId: 'R6MlUcmOul8', poster: 'https://studio.blender.org/files/public/thumbnail/a9/bc/a9bc1e6f8c771621f1dc7ed06cfbb11c_s.webp' },
        { title: 'Sintel', name: 'Sintel (2010)', year: 2010, youtubeId: 'eRsGyueVLvQ', poster: 'https://studio.blender.org/files/public/thumbnail/7b/1a/7b1ac6abc0c220d909b02a9c60500cf9_s.webp' },
        { title: 'Big Buck Bunny', name: 'Big Buck Bunny (2008)', year: 2008, youtubeId: 'aqz-KE-bpKQ', poster: 'https://studio.blender.org/files/public/thumbnail/bd/04/bd0431f8cc0400345741fa9e05036d7e_s.webp' },
        { title: 'Elephants Dream', name: 'Elephants Dream (2006)', year: 2006, youtubeId: 'TLkA0RELQ1g', poster: 'https://studio.blender.org/files/public/thumbnail/18/4e/184ef8780b4449281ed1540a9821d94c_s.webp' }
    ].map((film, idx) => ({
        title: film.title,
        name: film.name,
        path: 'demo/' + film.youtubeId,
        year: film.year,
        url: 'https://www.youtube.com/watch?v=' + film.youtubeId,
        youtube_url: 'https://www.youtube.com/watch?v=' + film.youtubeId,
        poster_url: film.poster,
        fallback_poster_url: 'https://i.ytimg.com/vi/' + film.youtubeId + '/hqdefault.jpg',
        hdr_type: 'Blender',
        mod_time: Date.UTC(film.year, 0, 1) / 1000 - idx,
        demo: true
    }));

    async function encodeAudioOnDemand(file, btn) {
        btn.disabled = true;
        btn.textContent = 'Queueing…';
        try {
            const res = await fetch('/api/audio/encode?url=' + encodeURIComponent(file.url), {
                method: 'POST'
            });
            if (!res.ok) {
                const msg = await res.text();
                throw new Error(msg.trim() || ('HTTP ' + res.status));
            }
            const data = await res.json();
            if (data.status === 'ready') {
                btn.textContent = 'Ready';
                loadFiles();
            } else {
                btn.textContent = 'Queued';
            }
        } catch (err) {
            btn.disabled = false;
            btn.textContent = '🎵 Encode';
            alert('Failed to queue audio transcode: ' + err.message);
        }
    }

    function createActionButtons(file) {
        const actions = document.createElement('div');
        actions.className = 'actions';

        if (file.demo && file.youtube_url) {
            const ytLink = document.createElement('a');
            ytLink.className = 'btn-youtube';
            ytLink.href = file.youtube_url;
            ytLink.target = '_blank';
            ytLink.rel = 'noopener noreferrer';
            ytLink.textContent = '▶ YouTube';
            actions.appendChild(ytLink);

            const tvBtn = document.createElement('button');
            tvBtn.type = 'button';
            tvBtn.className = 'btn-tv';
            tvBtn.textContent = '📺 TV';
            tvBtn.addEventListener('click', () => playOnTV(file.youtube_url, null, null, null));
            actions.appendChild(tvBtn);
            return actions;
        }

        if (!file.audio_url && (currentEncAudio === 'ondemand' || currentEncAudio === 'yes')) {
            const encBtn = document.createElement('button');
            encBtn.type = 'button';
            encBtn.className = 'btn-browser';
            encBtn.textContent = '🎵 Encode';
            encBtn.addEventListener('click', () => encodeAudioOnDemand(file, encBtn));
            actions.appendChild(encBtn);
        }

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
            playOnTV(file.url, file.subtitle_url || null, file.hdr_type || null, file.audio_url || null, file.audio_lufs, file.audio_peak)
        );

        actions.appendChild(browserBtn);
        actions.appendChild(tvBtn);
        return actions;
    }

    function stripExtension(name) {
        return (name || '').replace(/\.[^/.]+$/, '');
    }

    function displayTitle(file, stripExt) {
        if (file && file.title) {
            return file.title;
        }
        return stripExt ? stripExtension(file && file.name) : ((file && file.name) || '');
    }

    function renderFiles(files) {
        const list = document.getElementById('file-list');
        list.textContent = '';
        list.className = currentViewMode === 'poster' ? 'poster-strip' : '';

        if (!files || files.length === 0) {
            const empty = document.createElement('div');
            empty.className = 'empty-state';
            empty.textContent = 'No media files found.';
            list.appendChild(empty);
            return;
        }

        const fragment = document.createDocumentFragment();
        if (currentViewMode === 'poster') {
            files.forEach(file => {
                const label = displayTitle(file, true);
                const card = document.createElement('div');
                card.className = 'poster-card';

                const mediaBox = document.createElement('div');
                mediaBox.className = 'poster-art';
                mediaBox.addEventListener('click', () => {
                    if (file.demo && file.youtube_url) {
                        window.open(file.youtube_url, '_blank', 'noopener,noreferrer');
                        return;
                    }
                    playOnTV(file.url, file.subtitle_url || null, file.hdr_type || null, file.audio_url || null, file.audio_lufs, file.audio_peak);
                });

                if (file.poster_url) {
                    const img = document.createElement('img');
                    img.alt = label;
                    img.loading = 'lazy';
                    if (file.demo) {
                        img.referrerPolicy = 'no-referrer';
                    }
                    let usedFallback = false;
                    img.addEventListener('error', () => {
                        if (!usedFallback && file.fallback_poster_url && img.src !== file.fallback_poster_url) {
                            usedFallback = true;
                            img.src = file.fallback_poster_url;
                            return;
                        }
                        img.remove();
                        const fb = document.createElement('div');
                        fb.className = 'poster-fallback';
                        fb.textContent = label;
                        mediaBox.appendChild(fb);
                    });
                    setPosterSrc(img, thumbUrl(file.poster_url, thumbWidths.poster));
                    mediaBox.appendChild(img);
                } else {
                    const fb = document.createElement('div');
                    fb.className = 'poster-fallback';
                    fb.textContent = label;
                    mediaBox.appendChild(fb);
                }

                if (file.hdr_type) {
                    const badge = document.createElement('span');
                    badge.className = 'poster-hdr-badge';
                    badge.textContent = file.hdr_type;
                    mediaBox.appendChild(badge);
                }

                const meta = document.createElement('div');
                meta.className = 'poster-meta';

                const title = document.createElement('div');
                title.className = 'poster-title';
                title.title = file.title ? file.title + ' (' + file.name + ')' : file.name;
                title.textContent = label;
                meta.appendChild(title);

                if (file.year || file.subtitle_url || file.audio_url || typeof file.audio_lufs === 'number') {
                    const tags = document.createElement('div');
                    tags.className = 'poster-tags';
                    if (file.year && !label.includes(String(file.year))) tags.appendChild(createTag(String(file.year), false));
                    if (file.subtitle_url) tags.appendChild(createTag('CC', true));
                    if (file.audio_url) tags.appendChild(createTag('External Audio', true));
                    if (typeof file.audio_lufs === 'number') tags.appendChild(createTag(file.audio_lufs.toFixed(1) + ' LUFS', true));
                    meta.appendChild(tags);
                }

                meta.appendChild(createActionButtons(file));

                card.appendChild(mediaBox);
                card.appendChild(meta);
                fragment.appendChild(card);
            });
        } else {
            files.forEach(file => {
                const label = displayTitle(file, false);
                const item = document.createElement('div');
                item.className = 'file-item';

                if (file.poster_url) {
                    const thumb = document.createElement('img');
                    thumb.className = 'file-thumb';
                    thumb.alt = '';
                    thumb.loading = 'lazy';
                    if (file.demo) {
                        thumb.referrerPolicy = 'no-referrer';
                    }
                    let usedFallback = false;
                    thumb.addEventListener('error', () => {
                        if (!usedFallback && file.fallback_poster_url && thumb.src !== file.fallback_poster_url) {
                            usedFallback = true;
                            thumb.src = file.fallback_poster_url;
                            return;
                        }
                        thumb.remove();
                    });
                    setPosterSrc(thumb, thumbUrl(file.poster_url, thumbWidths.list));
                    item.appendChild(thumb);
                }

                const info = document.createElement('div');
                info.className = 'file-info';

                const nameRow = document.createElement('div');
                nameRow.className = 'file-name';
                nameRow.title = file.name;
                nameRow.appendChild(document.createTextNode(label + ' '));
                if (file.year && !label.includes(String(file.year))) {
                    nameRow.appendChild(createTag(String(file.year), false));
                }
                if (file.hdr_type) {
                    nameRow.appendChild(createTag(file.hdr_type, false));
                }
                if (file.subtitle_url) {
                    nameRow.appendChild(createTag('CC', true));
                }
                if (file.audio_url) {
                    nameRow.appendChild(createTag('External Audio', true));
                }
                if (typeof file.audio_lufs === 'number') {
                    nameRow.appendChild(createTag(file.audio_lufs.toFixed(1) + ' LUFS', true));
                }
                info.appendChild(nameRow);

                item.appendChild(info);
                item.appendChild(createActionButtons(file));
                fragment.appendChild(item);
            });
        }

        list.appendChild(fragment);
    }

    async function loadFiles() {
        try {
            const response = await fetch('/api/files');
            if (!response.ok) throw new Error('HTTP ' + response.status);
            allFiles = await response.json();
            applySearchFilter();
            const editSection = document.getElementById('edit-section');
            if (editSection && editSection.style.display !== 'none') {
                applyEditSearchFilter();
            }
        } catch (e) {
            document.getElementById('file-list').textContent = 'Failed to load media files.';
            const editList = document.getElementById('edit-file-list');
            if (editList) editList.textContent = 'Failed to load media files.';
        }
    }

    function applySearchFilter() {
        const source = currentDemoMode === 'yes' ? DEMO_FILES : allFiles;
        const query = (document.getElementById('file-search').value || '').trim().toLowerCase();
        const filtered = !query ? source : source.filter(file =>
            (file.title || '').toLowerCase().includes(query) ||
            (file.imdb_id || '').toLowerCase().includes(query) ||
            (file.name || '').toLowerCase().includes(query) ||
            (file.hdr_type || '').toLowerCase().includes(query) ||
            (file.year ? String(file.year).includes(query) : false)
        );
        renderFiles(sortFiles(filtered, currentSortMode));
    }

    let activePosterTarget = null;

    function clearActivePosterTarget() {
        if (activePosterTarget && activePosterTarget.box) {
            activePosterTarget.box.classList.remove('active-paste');
        }
        activePosterTarget = null;
    }

    function setActivePosterTarget(target) {
        if (activePosterTarget && activePosterTarget.box && activePosterTarget.box !== target.box) {
            activePosterTarget.box.classList.remove('active-paste');
        }
        activePosterTarget = target;
        target.box.classList.add('active-paste');
        target.box.focus();
    }

    function fileRelPath(file) {
        if (file && file.path) return file.path;
        if (file && file.url) {
            try {
                const parsed = new URL(file.url);
                if (parsed.pathname.startsWith('/stream/')) {
                    return decodeURIComponent(parsed.pathname.slice('/stream/'.length));
                }
            } catch (e) {
            }
        }
        return (file && file.name) || '';
    }

    function updateCachedFile(updated) {
        if (!updated) return;
        const targetPath = fileRelPath(updated);
        const idx = allFiles.findIndex(f => fileRelPath(f) === targetPath);
        if (idx >= 0) {
            allFiles[idx] = updated;
        }
        applySearchFilter();
    }

    function extractImageFromClipboard(clipboardData) {
        if (!clipboardData) return null;
        if (clipboardData.items) {
            for (let i = 0; i < clipboardData.items.length; i++) {
                const item = clipboardData.items[i];
                if (item.type && item.type.startsWith('image/')) {
                    const blob = item.getAsFile();
                    if (blob) return blob;
                }
            }
        }
        if (clipboardData.files) {
            for (let i = 0; i < clipboardData.files.length; i++) {
                const file = clipboardData.files[i];
                if (file.type && file.type.startsWith('image/')) {
                    return file;
                }
            }
        }
        return null;
    }

    function guessSearchQuery(fileName) {
        const base = stripExtension(fileName || '');
        let cleaned = base
            .replace(/\[[^\]]*\]/g, ' ')
            .replace(/[._]+/g, ' ')
            .replace(/[()]/g, ' ');
        cleaned = cleaned.replace(
            /\b(2160p|1080p|720p|480p|4k|uhd|bluray|blu-ray|bdrip|brrip|remux|web-dl|webdl|webrip|hdtv|dv|dovi|hdr|hdr10|hdr10plus|hlg|x264|x265|h264|h265|hevc|av1|truehd|atmos|dts|dtshd|dts-hd|eac3|ac3|flac|aac|ddp|10bit|repack\d*|proper|hybrid|recommended|theatrical\s+cut|unrated|extended)\b.*/i,
            ''
        );
        cleaned = cleaned.replace(/[-–—\s]+$/g, '').replace(/\s+/g, ' ').trim();
        return cleaned || base.trim();
    }

    function renderEditFiles(files) {
        const container = document.getElementById('edit-file-list');
        if (!container) return;
        clearActivePosterTarget();
        container.textContent = '';

        if (!files || files.length === 0) {
            const empty = document.createElement('div');
            empty.className = 'empty-state';
            empty.textContent = 'No media files found.';
            container.appendChild(empty);
            return;
        }

        const fragment = document.createDocumentFragment();
        files.forEach(file => {
            const relPath = fileRelPath(file);
            let currentFile = file;

            const item = document.createElement('div');
            item.className = 'edit-item';

            const posterCol = document.createElement('div');
            posterCol.className = 'edit-poster-col';

            const posterBox = document.createElement('div');
            posterBox.className = 'edit-poster-box';
            posterBox.tabIndex = 0;
            posterBox.setAttribute('role', 'button');
            posterBox.setAttribute('aria-label', 'Poster field for ' + file.name + '. Click and press Ctrl+V to paste image.');

            const statusEl = document.createElement('span');
            statusEl.className = 'edit-status';

            function setStatus(msg, kind) {
                statusEl.textContent = msg || '';
                statusEl.className = kind ? ('edit-status ' + kind) : 'edit-status';
            }

            function renderPosterBox(posterUrl) {
                posterBox.textContent = '';
                const overlay = document.createElement('div');
                overlay.className = 'edit-poster-overlay';
                overlay.textContent = 'Ctrl+V to paste';
                if (posterUrl) {
                    const img = document.createElement('img');
                    img.alt = displayTitle(currentFile, true);
                    img.loading = 'lazy';
                    img.addEventListener('error', () => {
                        img.remove();
                        const ph = document.createElement('div');
                        ph.className = 'edit-poster-placeholder';
                        ph.textContent = 'Click & Ctrl+V';
                        posterBox.insertBefore(ph, overlay);
                    });
                    setPosterSrc(img, posterUrl);
                    posterBox.appendChild(img);
                } else {
                    const ph = document.createElement('div');
                    ph.className = 'edit-poster-placeholder';
                    ph.textContent = 'Click & Ctrl+V';
                    posterBox.appendChild(ph);
                }
                posterBox.appendChild(overlay);
            }

            const posterActions = document.createElement('div');
            posterActions.className = 'edit-poster-actions';

            const choosePosterInput = document.createElement('input');
            choosePosterInput.type = 'file';
            choosePosterInput.accept = 'image/jpeg,image/png,image/webp,image/gif,image/*';
            choosePosterInput.hidden = true;

            const choosePosterBtn = document.createElement('button');
            choosePosterBtn.type = 'button';
            choosePosterBtn.className = 'btn-secondary';
            choosePosterBtn.textContent = 'Choose';
            choosePosterBtn.title = 'Choose a poster image file';

            const pastePosterBtn = document.createElement('button');
            pastePosterBtn.type = 'button';
            pastePosterBtn.className = 'btn-secondary';
            pastePosterBtn.textContent = 'Paste';
            pastePosterBtn.title = 'Paste image from clipboard';

            const imdbPosterBtn = document.createElement('button');
            imdbPosterBtn.type = 'button';
            imdbPosterBtn.className = 'btn-secondary';
            imdbPosterBtn.textContent = 'IMDb';
            imdbPosterBtn.title = 'Fetch poster from IMDb number';

            const clearPosterBtn = document.createElement('button');
            clearPosterBtn.type = 'button';
            clearPosterBtn.className = 'btn-danger btn-clear-poster';
            clearPosterBtn.textContent = '✕';
            clearPosterBtn.title = 'Remove custom poster';
            clearPosterBtn.style.display = currentFile.custom_poster ? '' : 'none';

            async function uploadPosterBlob(blob) {
                const isImgType = blob && ((blob.type || '').startsWith('image/') || /\.(jpe?g|png|webp|gif)$/i.test(blob.name || ''));
                if (!isImgType) {
                    setStatus('Not a supported image.', 'err');
                    return;
                }
                setStatus('Uploading poster…');
                try {
                    const fd = new FormData();
                    fd.append('path', relPath);
                    fd.append('file', blob, 'poster');
                    const res = await fetch('/api/files/poster', {
                        method: 'POST',
                        body: fd
                    });
                    if (!res.ok) {
                        const msg = (await res.text()).trim();
                        throw new Error(msg || ('HTTP ' + res.status));
                    }
                    const data = await res.json();
                    if (data.file) {
                        currentFile = data.file;
                        updateCachedFile(data.file);
                        renderPosterBox(data.file.poster_url);
                        clearPosterBtn.style.display = data.file.custom_poster ? '' : 'none';
                    }
                    setStatus('Poster saved ✓', 'ok');
                } catch (err) {
                    setStatus('Poster upload failed: ' + err.message, 'err');
                }
            }

            const posterTarget = {
                box: posterBox,
                uploadImage: uploadPosterBlob,
                setStatus
            };

            posterBox.addEventListener('click', () => {
                setActivePosterTarget(posterTarget);
                setStatus('Poster selected — press Ctrl+V to paste image, drop an image, or click Choose.');
            });

            posterBox.addEventListener('keydown', e => {
                if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault();
                    setActivePosterTarget(posterTarget);
                    setStatus('Poster selected — press Ctrl+V to paste image, drop an image, or click Choose.');
                }
            });

            ['dragenter', 'dragover'].forEach(type => {
                posterBox.addEventListener(type, e => {
                    e.preventDefault();
                    e.stopPropagation();
                    posterBox.classList.add('dragover');
                });
            });
            ['dragleave', 'drop'].forEach(type => {
                posterBox.addEventListener(type, e => {
                    e.preventDefault();
                    e.stopPropagation();
                    posterBox.classList.remove('dragover');
                });
            });
            posterBox.addEventListener('drop', e => {
                const dt = e.dataTransfer;
                if (dt && dt.files && dt.files.length > 0) {
                    uploadPosterBlob(dt.files[0]);
                }
            });

            choosePosterBtn.addEventListener('click', () => choosePosterInput.click());
            choosePosterInput.addEventListener('change', () => {
                if (choosePosterInput.files && choosePosterInput.files.length > 0) {
                    uploadPosterBlob(choosePosterInput.files[0]);
                }
                choosePosterInput.value = '';
            });

            pastePosterBtn.addEventListener('click', async () => {
                setActivePosterTarget(posterTarget);
                if (navigator.clipboard && typeof navigator.clipboard.read === 'function') {
                    try {
                        const items = await navigator.clipboard.read();
                        for (const clipItem of items) {
                            const imgType = clipItem.types.find(t => t.startsWith('image/'));
                            if (imgType) {
                                const blob = await clipItem.getType(imgType);
                                await uploadPosterBlob(blob);
                                return;
                            }
                        }
                        setStatus('No image found in clipboard.', 'err');
                        return;
                    } catch (err) {
                        // Fall through to Ctrl+V prompt on denied permission or non-secure context.
                    }
                }
                setStatus('Poster selected — press Ctrl+V to paste clipboard image.');
            });

            renderPosterBox(currentFile.poster_url);
            posterActions.appendChild(choosePosterBtn);
            posterActions.appendChild(pastePosterBtn);
            posterActions.appendChild(imdbPosterBtn);
            posterActions.appendChild(clearPosterBtn);
            posterCol.appendChild(posterBox);
            posterCol.appendChild(choosePosterInput);
            posterCol.appendChild(posterActions);

            const fieldsCol = document.createElement('div');
            fieldsCol.className = 'edit-fields';

            const metaRow = document.createElement('div');
            metaRow.className = 'edit-file-meta';
            const pathLabel = document.createElement('span');
            pathLabel.className = 'edit-file-path';
            pathLabel.textContent = relPath;
            metaRow.appendChild(pathLabel);
            if (currentFile.hdr_type) {
                metaRow.appendChild(createTag(currentFile.hdr_type, false));
            }
            fieldsCol.appendChild(metaRow);

            const nameRow = document.createElement('div');
            nameRow.className = 'edit-field-row';
            const nameLabel = document.createElement('label');
            nameLabel.textContent = 'Name';
            const titleInput = document.createElement('input');
            titleInput.type = 'text';
            titleInput.className = 'edit-title-input';
            titleInput.value = currentFile.title || '';
            titleInput.placeholder = stripExtension(currentFile.name);
            nameRow.appendChild(nameLabel);
            nameRow.appendChild(titleInput);
            fieldsCol.appendChild(nameRow);

            const imdbRow = document.createElement('div');
            imdbRow.className = 'edit-field-row';
            const imdbLabel = document.createElement('label');
            imdbLabel.textContent = 'IMDb';
            const imdbInput = document.createElement('input');
            imdbInput.type = 'text';
            imdbInput.className = 'edit-imdb-input';
            imdbInput.value = currentFile.imdb_id || '';
            imdbInput.placeholder = 'tt0133093 or 0133093';
            const fetchNameBtn = document.createElement('button');
            fetchNameBtn.type = 'button';
            fetchNameBtn.className = 'btn-browser';
            fetchNameBtn.textContent = 'Get Name';
            fetchNameBtn.title = 'Fetch name and poster from IMDb ID';
            const searchIMDbBtn = document.createElement('button');
            searchIMDbBtn.type = 'button';
            searchIMDbBtn.className = 'btn-secondary';
            searchIMDbBtn.textContent = 'Search IMDb';
            searchIMDbBtn.title = 'Search IMDb by title';
            imdbRow.appendChild(imdbLabel);
            imdbRow.appendChild(imdbInput);
            imdbRow.appendChild(fetchNameBtn);
            imdbRow.appendChild(searchIMDbBtn);
            fieldsCol.appendChild(imdbRow);

            const searchPanel = document.createElement('div');
            searchPanel.className = 'imdb-search-panel';
            searchPanel.style.display = 'none';

            const searchBar = document.createElement('div');
            searchBar.className = 'imdb-search-bar';
            const searchQueryInput = document.createElement('input');
            searchQueryInput.type = 'search';
            searchQueryInput.placeholder = 'Search IMDb title…';
            const runSearchBtn = document.createElement('button');
            runSearchBtn.type = 'button';
            runSearchBtn.className = 'btn-browser';
            runSearchBtn.textContent = 'Search';
            const closeSearchBtn = document.createElement('button');
            closeSearchBtn.type = 'button';
            closeSearchBtn.className = 'btn-secondary';
            closeSearchBtn.textContent = 'Close';
            searchBar.appendChild(searchQueryInput);
            searchBar.appendChild(runSearchBtn);
            searchBar.appendChild(closeSearchBtn);

            const searchResultsBox = document.createElement('div');
            searchResultsBox.className = 'imdb-search-results';

            searchPanel.appendChild(searchBar);
            searchPanel.appendChild(searchResultsBox);
            fieldsCol.appendChild(searchPanel);

            const footerRow = document.createElement('div');
            footerRow.className = 'edit-row-footer';
            const saveBtn = document.createElement('button');
            saveBtn.type = 'button';
            saveBtn.className = 'btn-tv';
            saveBtn.textContent = 'Save';
            footerRow.appendChild(saveBtn);
            footerRow.appendChild(statusEl);
            fieldsCol.appendChild(footerRow);

            function markDirty() {
                const changed =
                    titleInput.value.trim() !== (currentFile.title || '') ||
                    imdbInput.value.trim() !== (currentFile.imdb_id || '');
                item.classList.toggle('dirty', changed);
            }

            titleInput.addEventListener('focus', clearActivePosterTarget);
            imdbInput.addEventListener('focus', clearActivePosterTarget);
            searchQueryInput.addEventListener('focus', clearActivePosterTarget);
            titleInput.addEventListener('input', markDirty);
            imdbInput.addEventListener('input', markDirty);

            async function downloadIMDbPoster(imdbId) {
                const res = await fetch('/api/files/poster', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify({ path: relPath, imdb_id: imdbId })
                });
                if (!res.ok) {
                    const msg = (await res.text()).trim();
                    throw new Error(msg || ('HTTP ' + res.status));
                }
                const data = await res.json();
                if (data.imdb && data.imdb.imdb_id) {
                    imdbInput.value = data.imdb.imdb_id;
                }
                if (data.file) {
                    currentFile = data.file;
                    updateCachedFile(data.file);
                    renderPosterBox(data.file.poster_url);
                    clearPosterBtn.style.display = data.file.custom_poster ? '' : 'none';
                }
                markDirty();
                return data;
            }

            async function persistMetadata() {
                const res = await fetch('/api/files/metadata', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify({
                        path: relPath,
                        title: titleInput.value.trim(),
                        imdb_id: imdbInput.value.trim()
                    })
                });
                if (!res.ok) {
                    const msg = (await res.text()).trim();
                    throw new Error(msg || ('HTTP ' + res.status));
                }
                const data = await res.json();
                if (data.file) {
                    currentFile = data.file;
                    titleInput.value = data.file.title || '';
                    imdbInput.value = data.file.imdb_id || '';
                    updateCachedFile(data.file);
                }
                item.classList.remove('dirty');
                return data;
            }

            async function fetchIMDbName() {
                const rawId = imdbInput.value.trim();
                if (!rawId) {
                    imdbInput.focus();
                    setStatus('Enter an IMDb number first.', 'err');
                    return;
                }
                fetchNameBtn.disabled = true;
                imdbPosterBtn.disabled = true;
                saveBtn.disabled = true;
                setStatus('Looking up IMDb…');
                try {
                    const res = await fetch('/api/imdb/lookup?id=' + encodeURIComponent(rawId));
                    if (!res.ok) {
                        const msg = (await res.text()).trim();
                        throw new Error(msg || ('HTTP ' + res.status));
                    }
                    const info = await res.json();
                    if (info.imdb_id) {
                        imdbInput.value = info.imdb_id;
                    }
                    if (!info.title) {
                        setStatus('No title found for ' + (info.imdb_id || rawId), 'err');
                        return;
                    }
                    titleInput.value = info.title;
                    markDirty();
                    const yearPart = info.year ? (' (' + info.year + ')') : '';
                    setStatus('Saving ' + info.title + yearPart + '…');
                    await persistMetadata();
                    if (info.poster_url) {
                        setStatus('Saved: ' + info.title + yearPart + ' · Downloading poster…');
                        try {
                            await downloadIMDbPoster(info.imdb_id || rawId);
                            setStatus('Saved: ' + info.title + yearPart + ' + poster ✓', 'ok');
                        } catch (posterErr) {
                            setStatus('Saved: ' + info.title + yearPart + ' ✓ (poster failed: ' + posterErr.message + ')', 'ok');
                        }
                    } else {
                        setStatus('Saved: ' + info.title + yearPart + ' ✓', 'ok');
                    }
                } catch (err) {
                    setStatus('IMDb lookup failed: ' + err.message, 'err');
                } finally {
                    fetchNameBtn.disabled = false;
                    imdbPosterBtn.disabled = false;
                    saveBtn.disabled = false;
                }
            }

            async function fetchIMDbPoster() {
                const rawId = imdbInput.value.trim();
                if (!rawId) {
                    imdbInput.focus();
                    setStatus('Enter an IMDb number first.', 'err');
                    return;
                }
                imdbPosterBtn.disabled = true;
                setStatus('Downloading poster from IMDb…');
                try {
                    await downloadIMDbPoster(rawId);
                    setStatus('IMDb poster saved ✓', 'ok');
                } catch (err) {
                    setStatus('IMDb poster failed: ' + err.message, 'err');
                } finally {
                    imdbPosterBtn.disabled = false;
                }
            }

            async function applySearchResult(entry) {
                imdbInput.value = entry.imdb_id || '';
                titleInput.value = entry.title || '';
                searchPanel.style.display = 'none';
                markDirty();
                const yearPart = entry.year ? (' (' + entry.year + ')') : '';
                saveBtn.disabled = true;
                fetchNameBtn.disabled = true;
                imdbPosterBtn.disabled = true;
                setStatus('Saving ' + entry.title + yearPart + '…');
                try {
                    await persistMetadata();
                    if (entry.poster_url && entry.imdb_id) {
                        setStatus('Saved: ' + entry.title + yearPart + ' · Downloading poster…');
                        try {
                            await downloadIMDbPoster(entry.imdb_id);
                            setStatus('Saved: ' + entry.title + yearPart + ' + poster ✓', 'ok');
                        } catch (err) {
                            setStatus('Saved: ' + entry.title + yearPart + ' ✓ (poster failed: ' + err.message + ')', 'ok');
                        }
                    } else {
                        setStatus('Saved: ' + entry.title + yearPart + ' ✓', 'ok');
                    }
                } catch (err) {
                    setStatus('Save failed: ' + err.message, 'err');
                } finally {
                    saveBtn.disabled = false;
                    fetchNameBtn.disabled = false;
                    imdbPosterBtn.disabled = false;
                }
            }

            async function runIMDbSearch() {
                const q = searchQueryInput.value.trim();
                if (!q) {
                    searchQueryInput.focus();
                    return;
                }
                runSearchBtn.disabled = true;
                searchResultsBox.textContent = '';
                const loadingEl = document.createElement('div');
                loadingEl.className = 'imdb-search-empty';
                loadingEl.textContent = 'Searching IMDb…';
                searchResultsBox.appendChild(loadingEl);

                try {
                    const res = await fetch('/api/imdb/search?q=' + encodeURIComponent(q));
                    if (!res.ok) {
                        const msg = (await res.text()).trim();
                        throw new Error(msg || ('HTTP ' + res.status));
                    }
                    const data = await res.json();
                    const results = Array.isArray(data.results) ? data.results : [];
                    searchResultsBox.textContent = '';
                    if (results.length === 0) {
                        const emptyEl = document.createElement('div');
                        emptyEl.className = 'imdb-search-empty';
                        emptyEl.textContent = 'No IMDb matches found. Try shortening the query.';
                        searchResultsBox.appendChild(emptyEl);
                        return;
                    }
                    results.forEach(entry => {
                        const rowBtn = document.createElement('button');
                        rowBtn.type = 'button';
                        rowBtn.className = 'imdb-search-item';

                        if (entry.poster_url) {
                            const thumb = document.createElement('img');
                            thumb.className = 'imdb-search-thumb';
                            thumb.src = entry.poster_url;
                            thumb.alt = '';
                            thumb.loading = 'lazy';
                            thumb.referrerPolicy = 'no-referrer';
                            thumb.addEventListener('error', () => {
                                const ph = document.createElement('div');
                                ph.className = 'imdb-search-thumb';
                                ph.textContent = 'No img';
                                thumb.replaceWith(ph);
                            });
                            rowBtn.appendChild(thumb);
                        } else {
                            const ph = document.createElement('div');
                            ph.className = 'imdb-search-thumb';
                            ph.textContent = 'No img';
                            rowBtn.appendChild(ph);
                        }

                        const infoDiv = document.createElement('div');
                        infoDiv.className = 'imdb-search-info';

                        const titleDiv = document.createElement('div');
                        titleDiv.className = 'imdb-search-title';
                        titleDiv.textContent = entry.title + (entry.year ? (' (' + entry.year + ')') : '');
                        infoDiv.appendChild(titleDiv);

                        const metaParts = [entry.imdb_id];
                        if (entry.type) metaParts.push(entry.type);
                        if (entry.cast) metaParts.push(entry.cast);
                        const subDiv = document.createElement('div');
                        subDiv.className = 'imdb-search-sub';
                        subDiv.textContent = metaParts.join(' · ');
                        infoDiv.appendChild(subDiv);

                        rowBtn.appendChild(infoDiv);
                        rowBtn.addEventListener('click', () => applySearchResult(entry));
                        searchResultsBox.appendChild(rowBtn);
                    });
                } catch (err) {
                    searchResultsBox.textContent = '';
                    const errEl = document.createElement('div');
                    errEl.className = 'imdb-search-empty';
                    errEl.textContent = 'Search failed: ' + err.message;
                    searchResultsBox.appendChild(errEl);
                } finally {
                    runSearchBtn.disabled = false;
                }
            }

            async function removeCustomPoster() {
                clearPosterBtn.disabled = true;
                setStatus('Removing custom poster…');
                try {
                    const res = await fetch('/api/files/poster?path=' + encodeURIComponent(relPath), {
                        method: 'DELETE'
                    });
                    if (!res.ok) {
                        const msg = (await res.text()).trim();
                        throw new Error(msg || ('HTTP ' + res.status));
                    }
                    const data = await res.json();
                    if (data.file) {
                        currentFile = data.file;
                        updateCachedFile(data.file);
                        renderPosterBox(data.file.poster_url);
                        clearPosterBtn.style.display = data.file.custom_poster ? '' : 'none';
                    }
                    setStatus('Custom poster removed.', 'ok');
                } catch (err) {
                    setStatus('Failed to remove poster: ' + err.message, 'err');
                } finally {
                    clearPosterBtn.disabled = false;
                }
            }

            async function saveMetadata() {
                saveBtn.disabled = true;
                setStatus('Saving…');
                try {
                    await persistMetadata();
                    setStatus('Saved ✓', 'ok');
                } catch (err) {
                    setStatus('Save failed: ' + err.message, 'err');
                } finally {
                    saveBtn.disabled = false;
                }
            }

            fetchNameBtn.addEventListener('click', fetchIMDbName);
            searchIMDbBtn.addEventListener('click', () => {
                const isOpen = searchPanel.style.display !== 'none';
                if (isOpen) {
                    searchPanel.style.display = 'none';
                    return;
                }
                searchPanel.style.display = 'flex';
                if (!searchQueryInput.value.trim()) {
                    searchQueryInput.value = titleInput.value.trim() || guessSearchQuery(currentFile.name);
                }
                searchQueryInput.focus();
                runIMDbSearch();
            });
            runSearchBtn.addEventListener('click', runIMDbSearch);
            closeSearchBtn.addEventListener('click', () => {
                searchPanel.style.display = 'none';
            });
            searchQueryInput.addEventListener('keydown', e => {
                if (e.key === 'Enter') {
                    e.preventDefault();
                    runIMDbSearch();
                } else if (e.key === 'Escape') {
                    searchPanel.style.display = 'none';
                }
            });
            imdbPosterBtn.addEventListener('click', fetchIMDbPoster);
            clearPosterBtn.addEventListener('click', removeCustomPoster);
            saveBtn.addEventListener('click', saveMetadata);
            titleInput.addEventListener('keydown', e => {
                if (e.key === 'Enter') {
                    e.preventDefault();
                    saveMetadata();
                }
            });
            imdbInput.addEventListener('keydown', e => {
                if (e.key === 'Enter') {
                    e.preventDefault();
                    fetchIMDbName();
                }
            });

            item.appendChild(posterCol);
            item.appendChild(fieldsCol);
            fragment.appendChild(item);
        });

        container.appendChild(fragment);
    }

    function applyEditSearchFilter() {
        const input = document.getElementById('edit-search');
        const query = (input ? input.value : '').trim().toLowerCase();
        if (!query) {
            renderEditFiles(allFiles);
            return;
        }
        const filtered = allFiles.filter(file =>
            (file.title || '').toLowerCase().includes(query) ||
            (file.imdb_id || '').toLowerCase().includes(query) ||
            (file.path || '').toLowerCase().includes(query) ||
            (file.name || '').toLowerCase().includes(query) ||
            (file.hdr_type || '').toLowerCase().includes(query)
        );
        renderEditFiles(filtered);
    }

    // ---- IMDb auto-match wizard ----
    const wizard = { rows: [], running: false, cancelled: false };

    function imdbThumb(url, width) {
        if (!url) return '';
        return url.replace(/\._V1_[^/]*\.(jpe?g|png)$/i, '._V1_UX' + (width || 140) + '_.$1');
    }

    function normTitle(s) {
        return (s || '').toLowerCase()
            .normalize('NFKD').replace(/[\u0300-\u036f]/g, '')
            .replace(/['\u2018\u2019\u02bc]/g, '')
            .replace(/&/g, ' and ')
            .replace(/[^a-z0-9]+/g, ' ')
            .replace(/^(the|a|an) /, '')
            .trim();
    }

    function parseQueryAndYear(file) {
        let query = guessSearchQuery(file.name);
        let year = file.year || 0;
        const m = query.match(/^(.*\S)\s+\(?((?:19|20)\d{2})\)?$/);
        if (m) {
            query = m[1].trim();
            if (!year) year = parseInt(m[2], 10);
        }
        return { query, year };
    }

    function scoreCandidate(entry, query, year, idx) {
        let score = 10 - Math.min(idx, 10);
        const a = normTitle(entry.title);
        const b = normTitle(query);
        if (a && a === b) score += 50;
        else if (a && b && (a.startsWith(b) || b.startsWith(a))) score += 20;
        if (year && entry.year) {
            const d = Math.abs(entry.year - year);
            if (d === 0) score += 40;
            else if (d === 1) score += 20;
            else score -= 15;
        }
        const type = (entry.type || '').toLowerCase();
        if (type === 'feature' || type === 'movie') score += 15;
        else if (type.includes('tv movie') || type === 'video') score += 5;
        else if (type.includes('series') || type.includes('episode')) score -= 20;
        if (entry.poster_url) score += 3;
        return score;
    }

    async function imdbSearch(q) {
        const res = await fetch('/api/imdb/search?q=' + encodeURIComponent(q));
        if (!res.ok) throw new Error(((await res.text()).trim()) || ('HTTP ' + res.status));
        const data = await res.json();
        return Array.isArray(data.results) ? data.results : [];
    }

    async function matchRow(row) {
        row.status = 'Searching…';
        row.statusKind = '';
        renderWizardRow(row);
        try {
            let results = await imdbSearch(row.query);
            if (results.length === 0 && row.year) {
                results = await imdbSearch(row.query + ' ' + row.year);
            }
            const scored = results
                .map((e, i) => ({ entry: e, score: scoreCandidate(e, row.query, row.year, i) }))
                .sort((x, y) => y.score - x.score);
            row.candidates = scored.map(s => s.entry);
            row.selIdx = row.candidates.length ? 0 : -1;
            const best = scored[0];
            if (best) {
                row.title = best.entry.title;
                row.imdbId = best.entry.imdb_id;
                row.confident = best.score >= 60;
                row.apply = row.confident;
                row.status = row.confident ? 'Matched' : 'Low confidence — please check';
                row.statusKind = row.confident ? 'ok' : 'warn';
            } else {
                row.apply = false;
                row.status = 'No match — edit query and search';
                row.statusKind = 'err';
            }
        } catch (err) {
            row.candidates = [];
            row.selIdx = -1;
            row.apply = false;
            row.status = 'Search failed: ' + err.message;
            row.statusKind = 'err';
        }
        renderWizardRow(row);
        updateWizardFooter();
    }

    function renderWizardRow(row) {
        const el = row.el;
        if (!el) return;
        el.textContent = '';
        el.className = 'mw-row' + (row.apply ? ' selected' : '') + (row.statusKind === 'warn' ? ' warn' : '') + (row.statusKind === 'err' ? ' bad' : '');

        const check = document.createElement('input');
        check.type = 'checkbox';
        check.className = 'mw-check';
        check.checked = !!row.apply;
        check.disabled = wizard.running || !row.imdbId;
        check.title = 'Apply this match';
        check.addEventListener('change', () => {
            row.apply = check.checked;
            el.classList.toggle('selected', row.apply);
            updateWizardFooter();
        });
        el.appendChild(check);

        const posters = document.createElement('div');
        posters.className = 'mw-posters';
        const cur = document.createElement('div');
        cur.className = 'mw-poster mw-poster-cur';
        cur.title = 'Current poster';
        if (row.file.poster_url) {
            const img = document.createElement('img');
            img.src = row.file.poster_url;
            img.loading = 'lazy';
            img.addEventListener('error', () => img.remove());
            cur.appendChild(img);
        } else {
            cur.textContent = 'none';
        }
        const arrow = document.createElement('span');
        arrow.className = 'mw-arrow';
        arrow.textContent = '→';
        const sel = document.createElement('div');
        sel.className = 'mw-poster';
        sel.title = 'New poster from IMDb';
        const selEntry = row.selIdx >= 0 ? row.candidates[row.selIdx] : null;
        if (selEntry && selEntry.poster_url && row.posterOn) {
            const img = document.createElement('img');
            img.src = imdbThumb(selEntry.poster_url, 140);
            img.referrerPolicy = 'no-referrer';
            img.loading = 'lazy';
            img.addEventListener('error', () => img.remove());
            sel.appendChild(img);
        } else {
            sel.textContent = row.posterOn ? 'no poster' : 'keep';
        }
        posters.appendChild(cur);
        posters.appendChild(arrow);
        posters.appendChild(sel);
        el.appendChild(posters);

        const body = document.createElement('div');
        body.className = 'mw-body';

        const path = document.createElement('div');
        path.className = 'edit-file-path';
        path.textContent = row.relPath;
        body.appendChild(path);

        const fields = document.createElement('div');
        fields.className = 'mw-fields';
        const nameInput = document.createElement('input');
        nameInput.type = 'text';
        nameInput.placeholder = 'Name';
        nameInput.value = row.title || '';
        nameInput.disabled = wizard.running;
        nameInput.addEventListener('input', () => { row.title = nameInput.value; });
        const idInput = document.createElement('input');
        idInput.type = 'text';
        idInput.className = 'mw-id';
        idInput.placeholder = 'tt…';
        idInput.value = row.imdbId || '';
        idInput.disabled = wizard.running;
        idInput.addEventListener('change', () => {
            row.imdbId = idInput.value.trim();
            const idx = row.candidates.findIndex(c => c.imdb_id === row.imdbId);
            row.selIdx = idx;
            if (row.imdbId && !row.apply) row.apply = true;
            renderWizardRow(row);
            updateWizardFooter();
        });
        const posterLbl = document.createElement('label');
        posterLbl.className = 'mw-poster-toggle';
        const posterChk = document.createElement('input');
        posterChk.type = 'checkbox';
        posterChk.checked = !!row.posterOn;
        posterChk.disabled = wizard.running;
        posterChk.addEventListener('change', () => {
            row.posterOn = posterChk.checked;
            renderWizardRow(row);
        });
        posterLbl.appendChild(posterChk);
        posterLbl.appendChild(document.createTextNode(' poster'));
        fields.appendChild(nameInput);
        fields.appendChild(idInput);
        fields.appendChild(posterLbl);
        body.appendChild(fields);

        if (row.candidates.length > 0) {
            const strip = document.createElement('div');
            strip.className = 'mw-cands';
            row.candidates.slice(0, 8).forEach((c, i) => {
                const b = document.createElement('button');
                b.type = 'button';
                b.className = 'mw-cand' + (i === row.selIdx ? ' active' : '');
                b.disabled = wizard.running;
                b.title = c.title + (c.year ? ' (' + c.year + ')' : '') + ' · ' + c.imdb_id + (c.type ? ' · ' + c.type : '') + (c.cast ? ' · ' + c.cast : '');
                if (c.poster_url) {
                    const img = document.createElement('img');
                    img.src = imdbThumb(c.poster_url, 80);
                    img.referrerPolicy = 'no-referrer';
                    img.loading = 'lazy';
                    img.addEventListener('error', () => img.remove());
                    b.appendChild(img);
                }
                const cap = document.createElement('span');
                cap.textContent = c.title + (c.year ? ' (' + c.year + ')' : '');
                b.appendChild(cap);
                b.addEventListener('click', () => {
                    row.selIdx = i;
                    row.title = c.title;
                    row.imdbId = c.imdb_id;
                    row.apply = true;
                    row.status = 'Picked manually';
                    row.statusKind = 'ok';
                    renderWizardRow(row);
                    updateWizardFooter();
                });
                strip.appendChild(b);
            });
            body.appendChild(strip);
        }

        const qbar = document.createElement('div');
        qbar.className = 'imdb-search-bar';
        const qInput = document.createElement('input');
        qInput.type = 'search';
        qInput.value = row.query;
        qInput.placeholder = 'Search IMDb…';
        qInput.disabled = wizard.running;
        const qBtn = document.createElement('button');
        qBtn.type = 'button';
        qBtn.className = 'btn-secondary';
        qBtn.textContent = 'Search';
        qBtn.disabled = wizard.running;
        const doSearch = () => {
            const q = qInput.value.trim();
            if (!q) return;
            row.query = q;
            matchRow(row);
        };
        qBtn.addEventListener('click', doSearch);
        qInput.addEventListener('keydown', e => {
            if (e.key === 'Enter') { e.preventDefault(); doSearch(); }
        });
        const status = document.createElement('span');
        status.className = 'edit-status' + (row.statusKind ? ' ' + row.statusKind : '');
        status.textContent = row.status || '';
        qbar.appendChild(qInput);
        qbar.appendChild(qBtn);
        qbar.appendChild(status);
        body.appendChild(qbar);

        el.appendChild(body);
    }

    function updateWizardFooter() {
        const info = document.getElementById('mw-summary');
        const applyBtn = document.getElementById('mw-apply');
        const n = wizard.rows.filter(r => r.apply && r.imdbId).length;
        if (info) {
            const low = wizard.rows.filter(r => r.statusKind === 'warn' || r.statusKind === 'err').length;
            info.textContent = n + ' of ' + wizard.rows.length + ' selected' + (low ? ' · ' + low + ' need review' : '');
        }
        if (applyBtn) {
            applyBtn.disabled = wizard.running || n === 0;
            applyBtn.textContent = 'Apply ' + n + ' selected';
        }
    }

    function closeWizard() {
        wizard.cancelled = true;
        wizard.rows = [];
        const box = document.getElementById('match-wizard');
        if (box) {
            box.style.display = 'none';
            box.textContent = '';
        }
    }

    function openWizard() {
        const box = document.getElementById('match-wizard');
        if (!box) return;
        if (box.style.display !== 'none' && !wizard.running) {
            closeWizard();
            return;
        }
        if (wizard.running) return;
        wizard.cancelled = false;
        wizard.rows = [];
        box.style.display = 'block';
        box.textContent = '';

        const head = document.createElement('div');
        head.className = 'mw-head';
        const title = document.createElement('strong');
        title.textContent = 'Auto-Match IMDb';
        const onlyLbl = document.createElement('label');
        const onlyChk = document.createElement('input');
        onlyChk.type = 'checkbox';
        onlyChk.checked = true;
        onlyLbl.appendChild(onlyChk);
        onlyLbl.appendChild(document.createTextNode(' only files without IMDb ID'));
        const filterLbl = document.createElement('label');
        const filterChk = document.createElement('input');
        filterChk.type = 'checkbox';
        filterChk.checked = false;
        filterLbl.appendChild(filterChk);
        filterLbl.appendChild(document.createTextNode(' only current filter'));
        const count = document.createElement('span');
        count.className = 'mw-count';
        const startBtn = document.createElement('button');
        startBtn.type = 'button';
        startBtn.className = 'btn-browser';
        startBtn.textContent = 'Start matching';
        const closeBtn = document.createElement('button');
        closeBtn.type = 'button';
        closeBtn.className = 'btn-secondary';
        closeBtn.textContent = 'Close';
        closeBtn.addEventListener('click', closeWizard);

        function targetFiles() {
            let files = allFiles.slice();
            if (filterChk.checked) {
                const q = ((document.getElementById('edit-search') || {}).value || '').trim().toLowerCase();
                if (q) {
                    files = files.filter(f =>
                        (f.title || '').toLowerCase().includes(q) ||
                        (f.imdb_id || '').toLowerCase().includes(q) ||
                        (f.path || '').toLowerCase().includes(q) ||
                        (f.name || '').toLowerCase().includes(q));
                }
            }
            if (onlyChk.checked) files = files.filter(f => !f.imdb_id);
            return files;
        }
        function refreshCount() {
            const n = targetFiles().length;
            count.textContent = n + ' file' + (n === 1 ? '' : 's');
            startBtn.disabled = n === 0;
        }
        onlyChk.addEventListener('change', refreshCount);
        filterChk.addEventListener('change', refreshCount);
        refreshCount();

        head.appendChild(title);
        head.appendChild(onlyLbl);
        head.appendChild(filterLbl);
        head.appendChild(count);
        head.appendChild(startBtn);
        head.appendChild(closeBtn);
        box.appendChild(head);

        const list = document.createElement('div');
        list.className = 'mw-list';
        box.appendChild(list);

        const foot = document.createElement('div');
        foot.className = 'mw-foot';
        const summary = document.createElement('span');
        summary.id = 'mw-summary';
        const selAll = document.createElement('button');
        selAll.type = 'button';
        selAll.className = 'btn-secondary';
        selAll.textContent = 'Select all matched';
        selAll.addEventListener('click', () => {
            wizard.rows.forEach(r => { if (r.imdbId) r.apply = true; renderWizardRow(r); });
            updateWizardFooter();
        });
        const selNone = document.createElement('button');
        selNone.type = 'button';
        selNone.className = 'btn-secondary';
        selNone.textContent = 'Select none';
        selNone.addEventListener('click', () => {
            wizard.rows.forEach(r => { r.apply = false; renderWizardRow(r); });
            updateWizardFooter();
        });
        const applyBtn = document.createElement('button');
        applyBtn.type = 'button';
        applyBtn.id = 'mw-apply';
        applyBtn.className = 'btn-tv';
        applyBtn.addEventListener('click', applyWizard);
        foot.appendChild(summary);
        foot.appendChild(selAll);
        foot.appendChild(selNone);
        foot.appendChild(applyBtn);
        foot.style.display = 'none';
        box.appendChild(foot);

        startBtn.addEventListener('click', async () => {
            const files = targetFiles();
            if (files.length === 0) return;
            onlyChk.disabled = filterChk.disabled = startBtn.disabled = true;
            list.textContent = '';
            wizard.rows = files.map(file => {
                const { query, year } = parseQueryAndYear(file);
                const el = document.createElement('div');
                list.appendChild(el);
                return {
                    file, relPath: fileRelPath(file), query, year, el,
                    candidates: [], selIdx: -1, title: file.title || '', imdbId: '',
                    apply: false, posterOn: true, status: 'Queued', statusKind: ''
                };
            });
            wizard.rows.forEach(renderWizardRow);
            foot.style.display = 'flex';
            updateWizardFooter();

            let next = 0;
            let done = 0;
            const total = wizard.rows.length;
            const worker = async () => {
                while (!wizard.cancelled && next < total) {
                    const row = wizard.rows[next++];
                    await matchRow(row);
                    done++;
                    count.textContent = 'Matched ' + done + ' / ' + total;
                }
            };
            await Promise.all([worker(), worker(), worker()]);
            if (!wizard.cancelled) {
                count.textContent = 'Review matches, edit if needed, then Apply';
            }
        });
    }

    async function applyWizard() {
        const rows = wizard.rows.filter(r => r.apply && r.imdbId);
        if (rows.length === 0 || wizard.running) return;
        wizard.running = true;
        wizard.rows.forEach(renderWizardRow);
        updateWizardFooter();
        let ok = 0;
        for (const row of rows) {
            if (wizard.cancelled) break;
            row.status = 'Saving…';
            row.statusKind = '';
            renderWizardRow(row);
            try {
                const res = await fetch('/api/files/metadata', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify({ path: row.relPath, title: (row.title || '').trim(), imdb_id: row.imdbId })
                });
                if (!res.ok) throw new Error(((await res.text()).trim()) || ('HTTP ' + res.status));
                const data = await res.json();
                if (data.file) row.file = data.file;
                if (row.posterOn) {
                    row.status = 'Saved · downloading poster…';
                    renderWizardRow(row);
                    const pres = await fetch('/api/files/poster', {
                        method: 'POST',
                        headers: { 'Content-Type': 'application/json' },
                        body: JSON.stringify({ path: row.relPath, imdb_id: row.imdbId })
                    });
                    if (pres.ok) {
                        const pdata = await pres.json();
                        if (pdata.file) row.file = pdata.file;
                        row.status = 'Saved + poster ✓';
                    } else {
                        row.status = 'Saved ✓ (poster failed: ' + ((await pres.text()).trim() || pres.status) + ')';
                    }
                } else {
                    row.status = 'Saved ✓';
                }
                row.statusKind = 'ok';
                row.apply = false;
                ok++;
            } catch (err) {
                row.status = 'Save failed: ' + err.message;
                row.statusKind = 'err';
            }
            renderWizardRow(row);
        }
        wizard.running = false;
        wizard.rows.forEach(renderWizardRow);
        updateWizardFooter();
        const summary = document.getElementById('mw-summary');
        if (summary) summary.textContent = 'Applied ' + ok + ' of ' + rows.length + '. ' + summary.textContent;
        await loadFiles();
    }

    const AUDIO_PRESETS = {
        passthrough: { enc_audio: 'no' },
        'spdif-2ch-pcm': { enc_audio: 'yes', enc_audio_codec: 'flac', enc_audio_bitrate: '640k', enc_audio_bitdepth: '16', enc_audio_ch: '2', enc_audio_norm: 'yes' },
        'flac-21-16-norm': { enc_audio: 'yes', enc_audio_codec: 'flac', enc_audio_bitrate: '640k', enc_audio_bitdepth: '16', enc_audio_ch: '2.1', enc_audio_norm: 'yes' },
        'flac-2ch-16': { enc_audio: 'yes', enc_audio_codec: 'flac', enc_audio_bitrate: '640k', enc_audio_bitdepth: '16', enc_audio_ch: '2', enc_audio_norm: 'no' },
        'flac-2ch-24': { enc_audio: 'yes', enc_audio_codec: 'flac', enc_audio_bitrate: '640k', enc_audio_bitdepth: '24', enc_audio_ch: '2', enc_audio_norm: 'no' },
        'flac-21-16': { enc_audio: 'yes', enc_audio_codec: 'flac', enc_audio_bitrate: '640k', enc_audio_bitdepth: '16', enc_audio_ch: '2.1', enc_audio_norm: 'no' },
        'flac-21-24': { enc_audio: 'yes', enc_audio_codec: 'flac', enc_audio_bitrate: '640k', enc_audio_bitdepth: '24', enc_audio_ch: '2.1', enc_audio_norm: 'no' },
        'flac-51-16': { enc_audio: 'yes', enc_audio_codec: 'flac', enc_audio_bitrate: '640k', enc_audio_bitdepth: '16', enc_audio_ch: '6', enc_audio_norm: 'no' },
        'flac-51-24': { enc_audio: 'yes', enc_audio_codec: 'flac', enc_audio_bitrate: '640k', enc_audio_bitdepth: '24', enc_audio_ch: '6', enc_audio_norm: 'no' },
        'flac-71-24': { enc_audio: 'yes', enc_audio_codec: 'flac', enc_audio_bitrate: '640k', enc_audio_bitdepth: '24', enc_audio_ch: '8', enc_audio_norm: 'no' },
        'spdif-2ch-ac3': { enc_audio: 'yes', enc_audio_codec: 'ac3', enc_audio_bitrate: '192k', enc_audio_bitdepth: '16', enc_audio_ch: '2', enc_audio_norm: 'yes' },
        'ac3-21': { enc_audio: 'yes', enc_audio_codec: 'ac3', enc_audio_bitrate: '256k', enc_audio_bitdepth: '16', enc_audio_ch: '2.1', enc_audio_norm: 'yes' },
        'spdif-51-dd': { enc_audio: 'yes', enc_audio_codec: 'ac3', enc_audio_bitrate: '640k', enc_audio_bitdepth: '16', enc_audio_ch: '6', enc_audio_norm: 'no' },
        'earc-51-ddp': { enc_audio: 'yes', enc_audio_codec: 'eac3', enc_audio_bitrate: '640k', enc_audio_bitdepth: '16', enc_audio_ch: '6', enc_audio_norm: 'no' },
        'night-2ch-aac': { enc_audio: 'yes', enc_audio_codec: 'aac', enc_audio_bitrate: '192k', enc_audio_bitdepth: '16', enc_audio_ch: '2', enc_audio_norm: 'yes' }
    };

    function detectAudioPreset() {
        const encAudio = document.getElementById('cfg-enc-audio').value;
        if (encAudio === 'no') return 'passthrough';
        const codec = document.getElementById('cfg-enc-audio-codec').value;
        const bitrate = document.getElementById('cfg-enc-audio-bitrate').value.trim();
        const bitdepth = document.getElementById('cfg-enc-audio-bitdepth').value;
        const ch = document.getElementById('cfg-enc-audio-ch').value.trim();
        const norm = document.getElementById('cfg-enc-audio-norm').value;

        for (const [name, p] of Object.entries(AUDIO_PRESETS)) {
            if (p.enc_audio !== encAudio) continue;
            if (p.enc_audio_codec !== codec || p.enc_audio_ch !== ch || p.enc_audio_norm !== norm) continue;
            if (codec === 'flac') {
                if (p.enc_audio_bitdepth === bitdepth) return name;
            } else if (p.enc_audio_bitrate === bitrate) {
                return name;
            }
        }
        return 'custom';
    }

    function applyAudioPreset(name) {
        const p = AUDIO_PRESETS[name];
        if (!p) return;
        document.getElementById('cfg-enc-audio').value = p.enc_audio;
        if (p.enc_audio_codec) document.getElementById('cfg-enc-audio-codec').value = p.enc_audio_codec;
        if (p.enc_audio_bitrate) document.getElementById('cfg-enc-audio-bitrate').value = p.enc_audio_bitrate;
        if (p.enc_audio_bitdepth) document.getElementById('cfg-enc-audio-bitdepth').value = p.enc_audio_bitdepth;
        if (p.enc_audio_ch) document.getElementById('cfg-enc-audio-ch').value = p.enc_audio_ch;
        if (p.enc_audio_norm) document.getElementById('cfg-enc-audio-norm').value = p.enc_audio_norm;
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
            document.getElementById('cfg-pause-remaining').value = data.pause_remaining || 'yes';
            document.getElementById('cfg-fallback').value = data.fallback || 'yes';
            document.getElementById('cfg-dvforce').value = data.dvforce || 'yes';
            document.getElementById('cfg-dv7to81').value = data.dv7to81 || 'no';
            document.getElementById('cfg-tunneling').value = data.tunneling || 'no';
            document.getElementById('cfg-subtitles').value = data.subtitles || 'always';
            document.getElementById('cfg-hdmi-check').value = data.hdmi_check || 'no';
            document.getElementById('cfg-hdmi-check-ip').value = data.hdmi_check_ip || '';
            document.getElementById('cfg-enc-audio').value = data.enc_audio || 'no';
            currentEncAudio = data.enc_audio || 'no';
            document.getElementById('cfg-enc-audio-codec').value = data.enc_audio_codec || 'eac3';
            document.getElementById('cfg-enc-audio-bitrate').value = data.enc_audio_bitrate || '640k';
            document.getElementById('cfg-enc-audio-bitdepth').value = data.enc_audio_bitdepth || '16';
            document.getElementById('cfg-enc-audio-ch').value = data.enc_audio_ch || '6';
            const rawNorm = (data.enc_audio_norm || 'no').toLowerCase();
            document.getElementById('cfg-enc-audio-norm').value =
                rawNorm === 'loudnorm' ? 'yes' : (rawNorm === 'ebur128' ? 'client' : rawNorm);
            document.getElementById('cfg-tv-norm-target').value = data.tv_norm_target || '-14';
            document.getElementById('cfg-tv-norm-limiter').value = data.tv_norm_limiter || 'yes';
            document.getElementById('cfg-enc-audio-workers').value = data.enc_audio_workers || 'auto';
            document.getElementById('cfg-audio-preset').value = detectAudioPreset();
            document.getElementById('cfg-view-mode').value = data.view_mode || 'list';
            document.getElementById('cfg-sort-mode').value = normalizeSortMode(data.sort_mode);
            document.getElementById('cfg-mkv-poster').value = data.mkv_poster || 'no';
            document.getElementById('cfg-demo-mode').value = data.demo_mode || 'no';
            document.getElementById('cfg-thumb-poster-width').value = data.thumb_poster_width || '400';
            document.getElementById('cfg-thumb-list-width').value = data.thumb_list_width || '120';
            document.getElementById('cfg-thumb-tv-width').value = data.thumb_tv_width || '600';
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
            pause_remaining: document.getElementById('cfg-pause-remaining').value,
            fallback: document.getElementById('cfg-fallback').value,
            dvforce: document.getElementById('cfg-dvforce').value,
            dv7to81: document.getElementById('cfg-dv7to81').value,
            tunneling: document.getElementById('cfg-tunneling').value,
            subtitles: document.getElementById('cfg-subtitles').value,
            hdmi_check: document.getElementById('cfg-hdmi-check').value,
            hdmi_check_ip: document.getElementById('cfg-hdmi-check-ip').value.trim(),
            enc_audio: document.getElementById('cfg-enc-audio').value,
            enc_audio_codec: document.getElementById('cfg-enc-audio-codec').value,
            enc_audio_bitrate: document.getElementById('cfg-enc-audio-bitrate').value.trim(),
            enc_audio_bitdepth: document.getElementById('cfg-enc-audio-bitdepth').value,
            enc_audio_ch: document.getElementById('cfg-enc-audio-ch').value.trim(),
            enc_audio_norm: document.getElementById('cfg-enc-audio-norm').value,
            tv_norm_target: document.getElementById('cfg-tv-norm-target').value,
            tv_norm_limiter: document.getElementById('cfg-tv-norm-limiter').value,
            enc_audio_workers: document.getElementById('cfg-enc-audio-workers').value.trim() || 'auto',
            view_mode: document.getElementById('cfg-view-mode').value,
            sort_mode: normalizeSortMode(document.getElementById('cfg-sort-mode').value),
            mkv_poster: document.getElementById('cfg-mkv-poster').value,
            demo_mode: document.getElementById('cfg-demo-mode').value,
            thumb_poster_width: String(parseThumbWidth(document.getElementById('cfg-thumb-poster-width').value, 400)),
            thumb_list_width: String(parseThumbWidth(document.getElementById('cfg-thumb-list-width').value, 120)),
            thumb_tv_width: String(parseThumbWidth(document.getElementById('cfg-thumb-tv-width').value, 600))
        };

        try {
            const res = await fetch('/api/config', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify(payload)
            });
            if (!res.ok) throw new Error('HTTP ' + res.status);
            currentEncAudio = payload.enc_audio;
            currentDemoMode = payload.demo_mode === 'yes' ? 'yes' : 'no';
            applyThumbConfig(payload);
            setViewMode(payload.view_mode, true);
            setSortMode(payload.sort_mode, true);
            applySearchFilter();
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

    async function playOnTV(url, subUrl, hdrType, audioUrl, audioLufs, audioPeak) {
        if (!url) return;
        try {
            const params = new URLSearchParams({ url });
            if (subUrl) params.set('sub', subUrl);
            if (hdrType) params.set('hdr', hdrType);
            if (audioUrl) params.set('audio', audioUrl);
            if (typeof audioLufs === 'number' && Number.isFinite(audioLufs)) params.set('lufs', String(audioLufs));
            if (typeof audioPeak === 'number' && Number.isFinite(audioPeak)) params.set('peak', String(audioPeak));

            const res = await fetch('/api/play_on_tv?' + params.toString());
            if (!res.ok) {
                const detail = (await res.text()).trim();
                const msg = detail
                    ? 'Failed to send to TV: ' + detail
                    : 'Failed to send to TV. Ensure TV is on and the DirectStreamer app is open.';
                alert(msg);
            }
        } catch (e) {
            alert('Network error while communicating with backend.');
        }
    }

    let currentObjectUrl = null;
    let selectedLocalFile = null;
    let relaySocket = null;
    let relayStreamUrl = null;
    const activeRelayUploads = new Map();

    function releaseObjectUrl() {
        if (currentObjectUrl) {
            URL.revokeObjectURL(currentObjectUrl);
            currentObjectUrl = null;
        }
    }

    function stopLocalRelay() {
        activeRelayUploads.forEach(controller => controller.abort());
        activeRelayUploads.clear();
        if (relaySocket) {
            relaySocket.onclose = null;
            relaySocket.close();
            relaySocket = null;
        }
        relayStreamUrl = null;
    }

    function formatBytes(bytes) {
        if (bytes >= 1073741824) return (bytes / 1073741824).toFixed(2) + ' GB';
        if (bytes >= 1048576) return (bytes / 1048576).toFixed(1) + ' MB';
        return Math.max(1, Math.round(bytes / 1024)) + ' KB';
    }

    function startLocalRelay(file) {
        stopLocalRelay();
        selectedLocalFile = file;

        const titleEl = document.getElementById('drop-title');
        const hintEl = document.getElementById('drop-hint');
        const urlInput = document.getElementById('play-url-input');

        titleEl.textContent = file.name + ' (' + formatBytes(file.size) + ')';
        hintEl.textContent = 'Connecting relay to backend...';

        const wsProto = location.protocol === 'https:' ? 'wss:' : 'ws:';
        const params = new URLSearchParams({ name: file.name, size: String(file.size) });
        const ws = new WebSocket(wsProto + '//' + location.host + '/api/local-stream/ws?' + params.toString());
        relaySocket = ws;

        ws.onmessage = event => {
            let msg;
            try {
                msg = JSON.parse(event.data);
            } catch (e) {
                return;
            }

            if (msg.type === 'ready') {
                relayStreamUrl = msg.url;
                urlInput.value = msg.url;
                hintEl.textContent = 'Ready — click ▶ Browser or 📺 TV (keep this tab open while playing on TV)';
            } else if (msg.type === 'fetch') {
                const slice = file.slice(msg.start, msg.end + 1);
                const controller = new AbortController();
                activeRelayUploads.set(msg.req_id, controller);

                fetch('/api/local-stream/push/' + encodeURIComponent(msg.req_id), {
                    method: 'POST',
                    body: slice,
                    signal: controller.signal
                })
                    .catch(() => {})
                    .finally(() => activeRelayUploads.delete(msg.req_id));
            } else if (msg.type === 'cancel') {
                const controller = activeRelayUploads.get(msg.req_id);
                if (controller) {
                    controller.abort();
                    activeRelayUploads.delete(msg.req_id);
                }
            }
        };

        ws.onerror = () => {
            hintEl.textContent = 'Relay connection failed — local playback in Browser still works.';
        };

        ws.onclose = () => {
            activeRelayUploads.forEach(controller => controller.abort());
            activeRelayUploads.clear();
            relayStreamUrl = null;
            hintEl.textContent = 'Relay disconnected — drop the file again to stream to TV.';
        };
    }

    function closePlayerModal() {
        const modal = document.getElementById('player-modal');
        const player = document.getElementById('video-player');
        player.pause();
        player.removeAttribute('src');
        player.load();
        modal.style.display = 'none';
        releaseObjectUrl();
    }

    function selectLocalFile(file) {
        if (!file) return;
        if (!file.type.startsWith('video/') && !/\.(mkv|mp4|webm|mov|m4v)$/i.test(file.name)) {
            alert('That does not look like a video file.');
            return;
        }
        startLocalRelay(file);
    }

    function extractDroppedUrl(dataTransfer) {
        const uriList = dataTransfer.getData('text/uri-list');
        const text = uriList || dataTransfer.getData('text/plain') || '';
        const first = text.split(/\r?\n/).map(s => s.trim()).find(s => s && !s.startsWith('#'));
        return first && /^https?:\/\//i.test(first) ? first : null;
    }

    function initDropZone() {
        const zone = document.getElementById('drop-zone');
        const fileInput = document.getElementById('drop-file-input');

        zone.addEventListener('click', () => fileInput.click());
        zone.addEventListener('keydown', e => {
            if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault();
                fileInput.click();
            }
        });
        fileInput.addEventListener('change', () => {
            selectLocalFile(fileInput.files[0]);
            fileInput.value = '';
        });

        ['dragenter', 'dragover'].forEach(type => {
            zone.addEventListener(type, e => {
                e.preventDefault();
                zone.classList.add('dragover');
            });
        });
        ['dragleave', 'drop'].forEach(type => {
            zone.addEventListener(type, e => {
                e.preventDefault();
                zone.classList.remove('dragover');
            });
        });
        zone.addEventListener('drop', e => {
            const dt = e.dataTransfer;
            if (dt.files && dt.files.length > 0) {
                selectLocalFile(dt.files[0]);
                return;
            }
            const url = extractDroppedUrl(dt);
            if (url) {
                stopLocalRelay();
                selectedLocalFile = null;
                document.getElementById('play-url-input').value = url;
            }
        });

        // Stop the browser from navigating away if a file is dropped outside the zone.
        ['dragover', 'drop'].forEach(type => {
            window.addEventListener(type, e => e.preventDefault());
        });
    }

    document.querySelectorAll('.nav-link').forEach(link => {
        link.addEventListener('click', e => {
            e.preventDefault();
            switchTab(link.dataset.tab);
        });
    });

    document.getElementById('file-search').addEventListener('input', applySearchFilter);
    const editSearchEl = document.getElementById('edit-search');
    if (editSearchEl) {
        editSearchEl.addEventListener('input', applyEditSearchFilter);
    }
    const matchWizardBtn = document.getElementById('btn-match-wizard');
    if (matchWizardBtn) {
        matchWizardBtn.addEventListener('click', openWizard);
    }
    document.addEventListener('paste', e => {
        const editSection = document.getElementById('edit-section');
        if (!editSection || editSection.style.display === 'none' || !activePosterTarget) {
            return;
        }
        const activeEl = document.activeElement;
        if (activeEl && (activeEl.tagName === 'INPUT' || activeEl.tagName === 'TEXTAREA')) {
            return;
        }
        const imgBlob = extractImageFromClipboard(e.clipboardData);
        if (!imgBlob) {
            activePosterTarget.setStatus('Clipboard does not contain an image.', 'err');
            return;
        }
        e.preventDefault();
        activePosterTarget.uploadImage(imgBlob);
    });
    document.getElementById('btn-view-mode').addEventListener('click', () => {
        setViewMode(currentViewMode === 'poster' ? 'list' : 'poster', true);
    });
    const fileSortEl = document.getElementById('file-sort');
    if (fileSortEl) {
        fileSortEl.addEventListener('change', e => {
            setSortMode(e.target.value, true);
        });
    }
    document.getElementById('file-list').addEventListener('wheel', e => {
        const list = document.getElementById('file-list');
        if (currentViewMode === 'poster' && Math.abs(e.deltaY) > Math.abs(e.deltaX)) {
            list.scrollLeft += e.deltaY;
            e.preventDefault();
        }
    }, { passive: false });
    let activeSettingsCategory = 'general';

    function updateSettingsView() {
        const searchInput = document.getElementById('settings-search');
        const query = ((searchInput && searchInput.value) || '').trim().toLowerCase();
        const groups = document.querySelectorAll('#config-form .form-group[data-category]');
        const titleEl = document.getElementById('settings-category-title');
        const emptyEl = document.getElementById('settings-empty');
        let visibleCount = 0;

        groups.forEach(group => {
            if (query) {
                const text = (group.textContent || '').toLowerCase();
                const controls = group.querySelectorAll('input, select');
                let meta = '';
                controls.forEach(el => {
                    meta += ' ' + (el.id || '') + ' ' + (el.placeholder || '');
                });
                const match = text.includes(query) || meta.toLowerCase().includes(query);
                group.style.display = match ? '' : 'none';
                if (match) visibleCount++;
            } else {
                const match = group.dataset.category === activeSettingsCategory;
                group.style.display = match ? '' : 'none';
                if (match) visibleCount++;
            }
        });

        document.querySelectorAll('.settings-cat-btn').forEach(btn => {
            btn.classList.toggle('active', !query && btn.dataset.category === activeSettingsCategory);
        });

        if (titleEl) {
            if (query) {
                titleEl.textContent = 'Search results (' + visibleCount + ')';
            } else {
                const activeBtn = document.querySelector('.settings-cat-btn[data-category="' + activeSettingsCategory + '"]');
                titleEl.textContent = activeBtn ? activeBtn.textContent : 'Settings';
            }
        }
        if (emptyEl) {
            emptyEl.style.display = visibleCount === 0 ? '' : 'none';
        }
        const actionsEl = document.querySelector('#config-form .form-actions');
        if (actionsEl) {
            actionsEl.style.display = (!query && activeSettingsCategory === 'about') ? 'none' : '';
        }
    }

    async function loadAboutInfo() {
        const commitEl = document.getElementById('about-git-commit');
        const runtimeEl = document.getElementById('about-runtime');
        if (!commitEl && !runtimeEl) return;
        try {
            const res = await fetch('/api/about');
            if (!res.ok) throw new Error('HTTP ' + res.status);
            const data = await res.json();
            if (commitEl) {
                const shortHash = data.git_commit_short || data.git_commit || 'unknown';
                commitEl.textContent = shortHash;
                commitEl.title = data.git_commit || shortHash;
            }
            if (runtimeEl) {
                const parts = [data.go_version, data.os && data.arch ? data.os + '/' + data.arch : ''].filter(Boolean);
                runtimeEl.textContent = parts.length ? parts.join(' · ') : '—';
            }
        } catch (err) {
            if (commitEl) commitEl.textContent = 'unknown';
        }
    }

    function initSettingsUI() {
        const searchInput = document.getElementById('settings-search');
        if (searchInput) {
            searchInput.addEventListener('input', updateSettingsView);
        }
        document.querySelectorAll('.settings-cat-btn').forEach(btn => {
            btn.addEventListener('click', () => {
                activeSettingsCategory = btn.dataset.category || 'general';
                if (searchInput) searchInput.value = '';
                updateSettingsView();
                if (activeSettingsCategory === 'about') {
                    loadAboutInfo();
                }
            });
        });
        updateSettingsView();
        loadAboutInfo();
    }

    initSettingsUI();
    document.getElementById('config-form').addEventListener('submit', saveSettings);
    document.getElementById('cfg-audio-preset').addEventListener('change', e => {
        if (e.target.value !== 'custom') {
            applyAudioPreset(e.target.value);
        }
    });
    ['cfg-enc-audio', 'cfg-enc-audio-codec', 'cfg-enc-audio-bitrate', 'cfg-enc-audio-bitdepth', 'cfg-enc-audio-ch', 'cfg-enc-audio-norm'].forEach(id => {
        const el = document.getElementById(id);
        el.addEventListener('input', () => {
            document.getElementById('cfg-audio-preset').value = detectAudioPreset();
        });
        el.addEventListener('change', () => {
            document.getElementById('cfg-audio-preset').value = detectAudioPreset();
        });
    });
    document.getElementById('close-modal').addEventListener('click', closePlayerModal);

    document.getElementById('btn-play-url-browser').addEventListener('click', () => {
        const inputUrl = document.getElementById('play-url-input').value.trim();
        if (selectedLocalFile && inputUrl === relayStreamUrl) {
            releaseObjectUrl();
            currentObjectUrl = URL.createObjectURL(selectedLocalFile);
            playInBrowser(currentObjectUrl);
            return;
        }
        playInBrowser(inputUrl);
    });
    document.getElementById('btn-play-url-tv').addEventListener('click', () => {
        playOnTV(document.getElementById('play-url-input').value.trim(), null, null, null);
    });

    async function initViewMode() {
        updateViewModeButton();
        updateSortModeControl();
        const hasLocalViewMode = Boolean(localStorage.getItem('ds_view_mode'));
        const hasLocalSortMode = Boolean(localStorage.getItem('ds_sort_mode'));
        try {
            const res = await fetch('/api/config');
            if (!res.ok) return;
            const data = await res.json();
            currentEncAudio = data.enc_audio || 'no';
            if (data.demo_mode === 'yes' || data.demo_mode === 'no') {
                currentDemoMode = data.demo_mode;
            }
            applyThumbConfig(data);
            let changed = currentDemoMode === 'yes';
            if (!hasLocalViewMode && (data.view_mode === 'poster' || data.view_mode === 'list')) {
                currentViewMode = data.view_mode;
                updateViewModeButton();
                changed = true;
            }
            if (!hasLocalSortMode && data.sort_mode) {
                currentSortMode = normalizeSortMode(data.sort_mode);
                updateSortModeControl();
                changed = true;
            }
            if (changed || allFiles.length > 0) {
                applySearchFilter();
            }
        } catch (e) {
        }
    }

    initDropZone();
    initLogs();
    switchTab('file-list-section');
    initViewMode();
    loadFiles();
})();
