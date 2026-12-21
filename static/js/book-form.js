// JS del formulario de libro: búsqueda por ISBN (Open Library vía el
// servidor), hints de "se creará nuevo autor/editorial" y escáner de
// códigos de barras (zxing vendoreado, carga perezosa).
(function () {
  var isbnInput = document.getElementById('isbn');
  if (!isbnInput) return;

  // Solo dígitos en el ISBN, máximo 13 (como la versión React)
  isbnInput.addEventListener('input', function () {
    var v = isbnInput.value.replace(/\D/g, '').slice(0, 13);
    if (v !== isbnInput.value) isbnInput.value = v;
  });

  // --- Búsqueda por ISBN (Open Library vía el servidor) -----------------------
  var statusBox = document.getElementById('isbn-status');
  var STATUS_STYLES = {
    info: 'border-border bg-muted/50 text-muted-foreground',
    ok: 'border-green-600/40 bg-green-500/10 text-green-700 dark:text-green-400',
    warn: 'border-yellow-500/40 bg-yellow-500/10 text-yellow-700 dark:text-yellow-300',
    error: 'border-red-500/40 bg-red-500/10 text-red-700 dark:text-red-300'
  };
  function showStatus(kind, node) {
    if (!statusBox) return;
    statusBox.className = 'rounded-md border px-3 py-2 text-sm ' + STATUS_STYLES[kind];
    statusBox.replaceChildren(node);
  }
  function text(s) { return document.createTextNode(s); }

  function setValue(id, value) {
    var el = document.getElementById(id);
    if (el && value) { el.value = value; el.dispatchEvent(new Event('input')); }
  }
  function setAuthor(n, a) {
    // nombre primero: el listener del apellido recalcula el hint con ambos
    var first = document.getElementById('author' + n + 'FirstName');
    if (first) first.value = a.first || '';
    setValue('author' + n + 'LastName', a.last);
  }

  var searchBtn = document.getElementById('search-isbn');
  function runSearch() {
    var isbn = isbnInput.value.replace(/\D/g, '');
    if (isbn.length !== 10 && isbn.length !== 13) {
      showStatus('error', text('Ingresa un ISBN válido (10 o 13 dígitos).'));
      return;
    }
    var label = searchBtn.innerHTML;
    searchBtn.disabled = true;
    searchBtn.textContent = 'Buscando...';
    showStatus('info', text('Buscando en tu biblioteca y en Open Library…'));
    fetch('/dashboard/api/isbn?isbn=' + encodeURIComponent(isbn), { headers: { 'Accept': 'application/json' } })
      .then(function (r) { return r.json(); })
      .then(function (data) {
        if (!data.found) {
          showStatus('warn', text('No se encontró información para este ISBN. Puedes llenar los datos a mano.'));
          return;
        }
        if (data.exists) {
          var frag = document.createDocumentFragment();
          frag.append(text('Este libro ya está en tu biblioteca: '));
          var a = document.createElement('a');
          a.href = '/books/' + data.bookId;
          a.className = 'underline font-medium';
          a.textContent = data.title;
          frag.append(a);
          showStatus('warn', frag);
          return;
        }

        setValue('title', data.title);
        var authors = data.authors || [];
        if (authors.length > 0) setAuthor(1, authors[0]);
        if (data.publisher) setValue('publisherName', data.publisher);

        // Categoría por subject (solo si no se eligió ya una)
        var select = document.getElementById('categoryId');
        if (select && !select.value && data.subjects && data.subjects.length) {
          var subjects = data.subjects.join(' | ').toLowerCase();
          for (var i = 0; i < select.options.length; i++) {
            var opt = select.options[i];
            if (opt.value && subjects.indexOf(opt.text.toLowerCase()) !== -1) { select.value = opt.value; break; }
          }
        }

        // Mensaje + otros nombres del registro (pueden ser coautores, pero
        // también traductores o editores): se ofrecen, no se imponen.
        var frag2 = document.createDocumentFragment();
        frag2.append(text('Datos encontrados en ' + (data.source || 'Open Library') + '. Revisa antes de guardar.'));
        if (authors.length > 1) {
          var p = document.createElement('div');
          p.className = 'mt-2 flex flex-wrap items-center gap-2';
          p.append(text('Otros nombres en el registro (clic para usar como segundo autor):'));
          authors.slice(1).forEach(function (au) {
            var b = document.createElement('button');
            b.type = 'button';
            b.className = 'rounded-full border border-border bg-background px-2.5 py-0.5 text-xs hover:bg-accent cursor-pointer';
            b.textContent = (au.first ? au.first + ' ' : '') + au.last;
            b.addEventListener('click', function () { setAuthor(2, au); });
            p.append(b);
          });
          frag2.append(p);
        }
        showStatus('ok', frag2);
      })
      .catch(function () { showStatus('error', text('Error al buscar el ISBN. Intenta de nuevo.')); })
      .finally(function () {
        searchBtn.disabled = false;
        searchBtn.innerHTML = label;
      });
  }
  if (searchBtn) searchBtn.addEventListener('click', runSearch);
  // Enter en el campo ISBN busca en vez de enviar el formulario
  isbnInput.addEventListener('keydown', function (e) {
    if (e.key === 'Enter') { e.preventDefault(); if (searchBtn) runSearch(); }
  });

  // --- Autores: autollenado desde el datalist y hint de "nuevo autor" ---------
  // Las opciones del datalist son "Apellido, Nombre". Al seleccionar una, se
  // separan en los dos campos; el hint muestra el nombre completo del autor
  // que se crearía (como en el diseño original).
  function datalistValues(id) {
    var dl = document.getElementById(id);
    if (!dl) return [];
    return Array.prototype.map.call(dl.options, function (o) { return (o.value || '').trim(); });
  }

  function wireAuthorPair(lastId, firstId, datalistId) {
    var lastInput = document.getElementById(lastId);
    var firstInput = document.getElementById(firstId);
    if (!lastInput || !firstInput) return;
    var hint = document.createElement('p');
    hint.className = 'text-xs text-red-500 mt-1 hidden';
    lastInput.parentNode.appendChild(hint);
    var names = null;
    function known() {
      if (names === null) names = datalistValues(datalistId);
      return names;
    }
    function existsDisplay(display) {
      var v = display.toLowerCase();
      return known().some(function (n) { return n.toLowerCase() === v; });
    }
    function refreshHint() {
      var last = lastInput.value.trim();
      var first = firstInput.value.trim();
      if (!last) { hint.classList.add('hidden'); return; }
      var display = first ? last + ', ' + first : last;
      if (existsDisplay(display)) {
        hint.classList.add('hidden');
        return;
      }
      hint.textContent = 'Se creará un nuevo autor: ' + (first ? first + ' ' + last : last);
      hint.classList.remove('hidden');
    }
    lastInput.addEventListener('input', function () {
      // Selección del datalist ("Apellido, Nombre"): separar en ambos campos
      var v = lastInput.value.trim();
      if (v.indexOf(',') !== -1 && existsDisplay(v)) {
        var i = v.indexOf(',');
        lastInput.value = v.slice(0, i).trim();
        firstInput.value = v.slice(i + 1).trim();
      }
      refreshHint();
    });
    firstInput.addEventListener('input', refreshHint);
  }
  wireAuthorPair('author1LastName', 'author1FirstName', 'authors-list');
  wireAuthorPair('author2LastName', 'author2FirstName', 'authors-list');

  // Editorial: hint simple con el nombre
  (function () {
    var input = document.getElementById('publisherName');
    if (!input) return;
    var hint = document.createElement('p');
    hint.className = 'text-xs text-red-500 mt-1 hidden';
    input.parentNode.appendChild(hint);
    var known = null;
    input.addEventListener('input', function () {
      if (known === null) known = datalistValues('publishers-list').map(function (n) { return n.toLowerCase(); });
      var v = input.value.trim();
      if (v && known.indexOf(v.toLowerCase()) === -1) {
        hint.textContent = 'Se creará una nueva editorial: ' + v;
        hint.classList.remove('hidden');
      } else {
        hint.classList.add('hidden');
      }
    });
  })();

  // --- Escáner de códigos de barras -------------------------------------------
  // Loop de captura propio: getUserMedia + canvas + MultiFormatReader.
  // (El BrowserCodeReader de zxing-js tiene una condición de carrera con las
  // dimensiones del video que hacía que nunca decodificara.)
  var scanBtn = document.getElementById('scan-isbn');
  var overlay = document.getElementById('scanner-overlay');
  if (!scanBtn || !overlay) return;

  var video = document.getElementById('scanner-video');
  var statusEl = document.getElementById('scanner-status');
  var zxingLoaded = false;
  var scanStream = null;
  var scanTimer = null;

  function loadZXing() {
    return new Promise(function (resolve, reject) {
      if (zxingLoaded) return resolve();
      var s = document.createElement('script');
      s.src = '/static/js/vendor/zxing.min.js';
      s.onload = function () { zxingLoaded = true; resolve(); };
      s.onerror = reject;
      document.head.appendChild(s);
    });
  }

  function stopScanner() {
    if (scanTimer) { clearInterval(scanTimer); scanTimer = null; }
    if (scanStream) {
      scanStream.getTracks().forEach(function (t) { t.stop(); });
      scanStream = null;
    }
    video.srcObject = null;
    overlay.classList.add('hidden');
  }

  function startScanner() {
    overlay.classList.remove('hidden');
    statusEl.textContent = 'Coloca el código de barras dentro del recuadro';
    loadZXing().then(function () {
      // Solo formatos 1D de libros: detección más rápida y fiable
      var hints = new Map();
      hints.set(ZXing.DecodeHintType.POSSIBLE_FORMATS, [
        ZXing.BarcodeFormat.EAN_13,
        ZXing.BarcodeFormat.EAN_8,
        ZXing.BarcodeFormat.UPC_A,
        ZXing.BarcodeFormat.UPC_E
      ]);
      hints.set(ZXing.DecodeHintType.TRY_HARDER, true);
      var reader = new ZXing.MultiFormatReader();
      reader.setHints(hints);

      // Cámara trasera por constraints (las etiquetas de dispositivos están
      // vacías antes del permiso; enumerar deviceIds elegía la frontal).
      return navigator.mediaDevices.getUserMedia({
        video: {
          facingMode: { ideal: 'environment' },
          width: { ideal: 1280 },
          height: { ideal: 720 }
        }
      }).then(function (stream) {
        scanStream = stream;
        video.srcObject = stream;
        return video.play();
      }).then(function () {
        var canvas = document.createElement('canvas');
        var ctx = canvas.getContext('2d', { willReadFrequently: true });
        scanTimer = setInterval(function () {
          if (!video.videoWidth || !video.videoHeight) return;
          canvas.width = video.videoWidth;
          canvas.height = video.videoHeight;
          ctx.drawImage(video, 0, 0);
          try {
            var source = new ZXing.HTMLCanvasElementLuminanceSource(canvas);
            var bitmap = new ZXing.BinaryBitmap(new ZXing.HybridBinarizer(source));
            var result = reader.decodeWithState(bitmap);
            var digits = result.getText().replace(/\D/g, '');
            if (digits.length === 13 || digits.length === 10) {
              isbnInput.value = digits;
              isbnInput.dispatchEvent(new Event('input'));
              stopScanner();
              if (searchBtn) runSearch(); // escanear ⇒ buscar de una vez
            }
          } catch (e) {
            // NotFoundException en frames sin código: seguir intentando
            if (!(e instanceof ZXing.NotFoundException)) {
              console.error('Scanning error:', e);
            }
          }
        }, 250);
      });
    }).catch(function (err) {
      console.error('Failed to start scanner:', err);
      statusEl.textContent = 'No se pudo iniciar la cámara. Verifica los permisos y que la página use HTTPS.';
    });
  }

  scanBtn.addEventListener('click', startScanner);
  document.getElementById('scanner-close').addEventListener('click', stopScanner);
})();
