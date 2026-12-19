// check-host.net clone — frontend demo (no backend; results are simulated)
// Node list & per-node metadata mirror the public check-host.net node table.

var NODES = [
  ["at", "Austria, Vienna", "at1", "185.224.3.111", "Digital Realty VIE2", "PipeHost", "AS64457"],
  ["az", "Azerbaijan, Baku", "az1", "95.86.162.19", "JEZA CLOUD LLC", "jezahost", "AS218452"],
  ["br", "Brazil, Sao Paulo", "br1", "45.162.230.209", "Qnax Data Center do Brasil", "Qnax", "AS268581"],
  ["bg", "Bulgaria, Sofia", "bg1", "93.123.16.89", "TELEPOINT", "OHOST.BG LLC", "AS9028"],
  ["ca", "Canada, Vancouver", "ca1", "198.135.169.20", "Cologix VAN3", "Soraxus Networks Inc.", "AS396993"],
  ["fr", "France, Paris", "fr2", "195.154.114.92", "Scaleway DC2", "ABCVG.net", "AS12876"],
  ["de", "Germany, Frankfurt", "de4", "185.37.147.117", "Frankfurt am Main (FRA1)", "meerfarbig", "AS34549"],
  ["de", "Germany, Langen", "de2", "185.244.28.180", "Tornado Datacenter", "1337 Hosting", "AS212000"],
  ["de", "Germany, Nuremberg", "de1", "142.132.174.167", "Hetzner Nuremberg (NBG1)", "WAIcore", "AS24940"],
  ["hk", "Hong Kong, Hong Kong", "hk1", "141.98.234.68", "China Telecom Global", "4VPS.su", "AS207713"],
  ["hu", "Hungary, Nyiregyhaza", "hu1", "45.9.168.235", "GIGANET", "MAXKO Hosting", "AS211619"],
  ["is", "Iceland, Reykjavik", "is1", "151.243.181.239", "Verne Global", "PerLod", "AS57043"],
  ["in", "India, Mumbai", "in1", "185.2.49.57", "Yotta NM1", "Serververse", "AS218984"],
  ["in", "India, Rajpura", "in2", "162.141.0.13", "Netpool DC1", "Netpool", "AS215228"],
  ["id", "Indonesia, Jakarta", "id1", "178.83.180.17", "APJII-Cyber JAKARTA", "Atlantic-Server", "AS200177"],
  ["id", "Indonesia, Jakarta", "id2", "103.42.116.205", "Gedung Cyber", "Dihostingin", "AS141968"],
  ["ir", "Iran, Isfahan", "ir2", "195.182.38.164", "Poshtvar ServerDC", "Poshtvar Server", "AS209279"],
  ["ir", "Iran, Qom", "ir6", "45.135.242.142", "Noor-IDC", "9craft.ir", "AS206596"],
  ["ir", "Iran, Shiraz", "ir3", "77.104.108.3", "TIC, SC2", "Mizbandade", "AS213953"],
  ["ir", "Iran, Shiraz", "ir4", "195.234.80.20", "Shiraz Electronic Tower Data Center", "AbrishamCLOUD", "AS212077"],
  ["ir", "Iran, Tehran", "ir1", "185.105.238.209", "Netiran Data Center-DC3", "Netiran Data Center", "AS47430"],
  ["ir", "Iran, Tehran", "ir5", "88.135.75.5", "Mahan Cloud DC", "Mahan Cloud", "AS214431"],
  ["ir", "Iran, Tehran", "ir7", "91.102.127.2", "Pishgaman Data Center", "Varesh Cloud", "AS213727"],
  ["ir", "Iran, Tehran", "ir8", "178.239.146.199", "Respina Tehran", "Pasargadmizban", "AS214361"],
  ["il", "Israel, Netanya", "il2", "195.211.24.52", "Cloudlease Netanya Israel", "CLOUDLEASE", "AS206446"],
  ["il", "Israel, Tel Aviv", "il1", "94.154.123.196", "Bezeq international", "CLOUDLEASE", "AS206446"],
  ["it", "Italy, Milan", "it2", "185.25.204.60", "Servereasy S.R.L. (Milano - via Enrico Fermi 51)", "GameHosting Italia", "AS60798"],
  ["it", "Italy, Milan", "it3", "185.119.19.182", "Seeweb Srl (Milano - via Caldera 21)", "LAKENETWORKS", "AS6517"],
  ["jp", "Japan, Tokyo", "jp1", "103.214.169.52", "Colt TDC1", "SiCloud", "AS149042"],
  ["kz", "Kazakhstan, Karaganda", "kz1", "185.120.77.165", "Kazakhtelecom", "gohost.kz", "AS203087"],
  ["md", "Moldova, Chisinau", "md1", "178.17.171.235", "Trabia Network", "Trabia Network", "AS43289"],
  ["nl", "Netherlands, Amsterdam", "nl1", "185.209.161.145", "BIT", "King-Servers", "AS14576"],
  ["nl", "Netherlands, Meppel", "nl2", "195.211.27.85", "Serverius DC2", "CLOUDLEASE", "AS206446"],
  ["pl", "Poland, Warsaw", "pl1", "31.77.75.63", "Mevspace 2", "Atoro Hosting", "AS207208"],
  ["pl", "Poland, Warsaw", "pl2", "195.137.244.1", "Equnix WA1", "Hostiko", "AS214379"],
  ["pt", "Portugal, Viana", "pt1", "185.83.213.25", "CLOUDITY", "CLOUDITY", "AS44222"],
  ["ro", "Romania, Bucharest", "ro1", "107.149.201.15", "NXDATA-1", "NeoHost", "AS211281"],
  ["ru", "Russia, Moscow", "ru1", "185.130.104.238", "Telenet", "King-Servers", "AS14576"],
  ["ru", "Russia, Saint Petersburg", "ru3", "95.215.108.62", "Xelent", "4VPS.su", "AS207713"],
  ["rs", "Serbia, Belgrade", "rs1", "194.146.57.64", "CETIN", "mCloud", "AS35779"],
  ["sg", "Singapore, Singapore", "sg1", "217.15.166.168", "Contabo Singapore Data Center", "SpaceCore", "AS141995"],
  ["si", "Slovenia, Maribor", "si1", "83.143.119.103", "T2 Datacenter", "PipeHost", "AS49592"],
  ["es", "Spain, Barcelona", "es2", "194.26.100.165", "Templus Barcelona DC", "CubePath", "AS26141"],
  ["es", "Spain, Madrid", "es1", "78.40.111.151", "Cogent Madrid DC", "Hostealo.es", "AS215691"],
  ["se", "Sweden, Stockholm", "se1", "143.246.193.61", "Inleed Stockholm", "Alexhost SRL", "AS200019"],
  ["se", "Sweden, Stockholm", "se2", "195.137.245.1", "Obenet", "Hostiko", "AS214379"],
  ["ch", "Switzerland, Zurich", "ch1", "141.255.165.104", "Private Layer", "Swiss-VPS", "AS51852"],
  ["ch", "Switzerland, Zurich", "ch2", "81.6.41.187", "Residential (Init7 Fiber)", "Init7", "AS13030"],
  ["tr", "Turkey, Istanbul", "tr1", "185.23.17.21", "TAYNET DC", "TAYNET", "AS211557"],
  ["tr", "Turkey, Istanbul", "tr2", "77.92.151.181", "Datacasa DC IST-1", "Netlen", "AS44620"],
  ["gb", "UK, London", "uk1", "107.181.134.162", "Equinix London LD5", "YottaSrc", "AS213535"],
  ["ua", "Ukraine, Khmelnytskyi", "ua1", "185.86.77.126", "GMhost", "GMhost", "AS201094"],
  ["ua", "Ukraine, Kyiv", "ua3", "145.224.101.182", "Starlink", "h2.nexus", "AS14593"],
  ["us", "USA, Atlanta", "us3", "147.45.60.14", "55 Marietta", "4VPS.su", "AS215540"],
  ["us", "USA, Dallas", "us2", "64.72.205.76", "Evocative 4/Carrier-1", "FreakHosting", "AS215703"],
  ["us", "USA, Los Angeles", "us1", "38.145.202.12", "Enzu LAX4", "BudgetVM", "AS18978"],
  ["us", "USA, Miami", "us4", "157.254.174.204", "DataBank MI1", "CubePath", "AS26141"],
  ["us", "USA, New York", "us5", "162.217.248.181", "PureVoltage NY DC", "YottaSrc", "AS213535"],
  ["vn", "Vietnam, Ho Chi Minh City", "vn1", "45.252.248.142", "FPT FTI District 7", "AZDIGI", "AS63760"]
];

// Demo rtt data (ms): values from the reference screenshot for the visible rows,
// plausible values for the rest.
var DEMO_RTT = {
  at1: [8.8, 8.9, 8.9], az1: [77.1, 77.5, 78.3], br1: [198.5, 201.3, 205.5], bg1: [26.7, 26.8, 27.0],
  ca1: [140.9, 142.0, 145.3], fr2: [13.2, 13.4, 13.8], de4: [4.3, 4.5, 4.6], de2: [4.1, 4.2, 4.5],
  de1: [0.7, 1.1, 2.1], hk1: [183.6, 183.7, 183.8], hu1: [20.8, 21.6, 22.4], is1: [45.1, 47.1, 52.2],
  in1: [199.1, 199.3, 199.4], in2: [196.9, 197.4, 197.9], id1: [164.8, 164.9, 165.0], id2: [164.1, 164.2, 164.3],
  ir2: [85.1, 85.5, 85.9], ir6: [81.2, 81.8, 82.2], ir3: [116.7, 121.9, 125.7], ir4: [89.8, 90.2, 91.1],
  ir1: [84.0, 84.0, 84.1], ir5: [71.3, 72.5, 75.4], ir7: [90.2, 91.5, 93.0], ir8: [89.9, 91.0, 91.8],
  il2: [62.4, 63.1, 64.0], il1: [68.9, 69.5, 70.3], it2: [14.8, 15.2, 15.7], it3: [16.2, 16.6, 17.1],
  jp1: [229.3, 231.0, 233.8], kz1: [92.5, 93.8, 95.1], md1: [33.4, 34.0, 34.9], nl1: [6.9, 7.2, 7.6],
  nl2: [8.4, 8.8, 9.3], pl1: [24.6, 25.1, 25.8], pl2: [23.9, 24.5, 25.2], pt1: [44.7, 45.3, 46.0],
  ro1: [36.8, 37.4, 38.1], ru1: [54.2, 55.0, 56.1], ru3: [47.9, 48.6, 49.4], rs1: [27.3, 28.0, 28.9],
  sg1: [176.4, 177.9, 179.5], si1: [18.6, 19.1, 19.8], es2: [33.1, 33.8, 34.6], es1: [37.2, 37.9, 38.8],
  se1: [29.5, 30.1, 30.9], se2: [31.2, 31.8, 32.6], ch1: [12.1, 12.6, 13.2], ch2: [11.4, 11.9, 12.5],
  tr1: [48.3, 49.0, 49.9], tr2: [52.6, 53.4, 54.3], uk1: [17.8, 18.3, 18.9], ua1: [41.5, 42.2, 43.0],
  ua3: [44.0, 44.8, 45.7], us3: [112.4, 113.6, 115.0], us2: [128.9, 130.2, 131.8], us1: [147.3, 148.8, 150.6],
  us4: [134.6, 135.9, 137.4], us5: [98.7, 99.9, 101.3], vn1: [241.5, 243.8, 246.2]
};

var TARGET_IP = '1.1.1.1';
var DEMO_XRAY_SERVER = '147.45.60.14';
// demo metadata for the xray banner (offline mode; sample share config)
var DEMO_XRAY_META = {
  protocol: 'vless', host: 'demo.xray.example.com', port: 443,
  ip: DEMO_XRAY_SERVER, remark: 'demo-node',
  location: { country_code: 'us', country: 'USA', city: 'Atlanta' }
};
var current_tool = 'ping';
var fill_timers = [];

/* ---------- table rendering ---------- */

function result_data(node, tool) {
  var r = DEMO_RTT[node[2]];
  if (tool === 'ping') {
    return { result: '4 / 4', rtt: r[0].toFixed(1) + ' / ' + r[1].toFixed(1) + ' / ' + r[2].toFixed(1) + ' ms', ip: TARGET_IP };
  }
  if (tool === 'http') {
    var t = [(r[0] * 3 / 1000).toFixed(3), (r[1] * 3 / 1000).toFixed(3), (r[2] * 3 / 1000).toFixed(3)].join(' / ') + ' s';
    return { result: '200 OK', rtt: t, ip: TARGET_IP };
  }
  if (tool === 'tcp' || tool === 'udp') {
    var t2 = [(r[0] / 4).toFixed(1), (r[1] / 4).toFixed(1), (r[2] / 4).toFixed(1)].join(' / ') + ' ms';
    return { result: '1 / 1', rtt: t2, ip: TARGET_IP };
  }
  if (tool === 'xray') {
    return { result: '204 OK', rtt: (r[1] * 8).toFixed(1) + ' ms', ip: DEMO_XRAY_SERVER };
  }
  // dns
  return { result: TARGET_IP, rtt: (r[1] / 10).toFixed(1) + ' ms', ip: node[3] };
}

function row_html(node) {
  var flag = node[0], loc = node[1], short = node[2], ip = node[3], dc = node[4], isp = node[5], as = node[6];
  var flagImg = (flag && flag !== 'xx')
    ? '<img class="flag inline" src="images/flags2/' + escapeHtml(flag) + '.svg" alt="' + escapeHtml(flag) + '" /> '
    : '';
  var pop;
  if (live.available) {
    pop =
      '<div class="popover_container hidden z-50 absolute bg-prewhite dark:bg-zinc-700 border border-gray-300 dark:border-zinc-500 rounded-sm overflow-visible p-1" id="popover_id_' + short + '">' +
        '<div class="popover_content bg-white dark:bg-zinc-700 text-sm"><div class="flex-auto w-full">' +
          '<table class="table-auto w-full">' +
            '<tr><td>Node ID</td><td>' + escapeHtml(short) + '</td></tr>' +
            '<tr><td>Location</td><td>' + escapeHtml(loc) + '</td></tr>' +
            '<tr><td>Target IP</td><td>' + escapeHtml(ip || '…') + '</td></tr>' +
            (isp ? '<tr><td>ISP</td><td>' + escapeHtml(isp) + '</td></tr>' : '') +
            (as ? '<tr><td>AS number</td><td>' + escapeHtml(as) + '</td></tr>' : '') +
          '</table>' +
        '</div></div>' +
        '<div class="parrow" data-popper-arrow><div class="parrow-basic"><div class="parrow-border"></div><div class="parrow-bg"></div></div></div>' +
      '</div>';
  } else {
    pop =
      '<div class="popover_container hidden z-50 absolute bg-prewhite dark:bg-zinc-700 border border-gray-300 dark:border-zinc-500 rounded-sm overflow-visible p-1" id="popover_id_' + short + '">' +
        '<div class="popover_content bg-white dark:bg-zinc-700 text-sm"><div class="flex-auto w-full">' +
          '<table class="table-auto w-full">' +
            '<tr><td>Node</td><td><a href="#" onclick="return false;">' + short + '.node.check-host.cv</a></td></tr>' +
            '<tr><td>IP</td><td><a href="#" onclick="return false;">' + ip + '</a></td></tr>' +
            '<tr><td>Datacenter</td><td>' + dc + '</td></tr>' +
            '<tr><td>ISP</td><td>' + isp + '</td></tr>' +
            '<tr><td>AS number</td><td><a href="#" onclick="return false;">' + as + '</a> <img class="icon-external dark:invert" src="images/external.svg" /> (bgp.tools)</td></tr>' +
          '</table>' +
        '</div></div>' +
        '<div class="parrow" data-popper-arrow><div class="parrow-basic"><div class="parrow-border"></div><div class="parrow-bg"></div></div></div>' +
      '</div>';
  }
  return '<tr data-short="' + short + '">' +
    '<td class="location whitespace-nowrap"><div class="node_info tooltip"><div class="overflow-hidden text-ellipsis">' +
      flagImg +
      '<span class="popover_action cursor-pointer border-dashed border-b border-gray-600 dark:border-gray-400" onclick="open_popover(event, \'' + short + '\')">' + escapeHtml(loc) + '</span>' +
    '</div>' + pop + '</div></td>' +
    '<td class="result" id="result_' + short + '"><div class="h-3 preloader"></div></td>' +
    '<td class="rtt" id="result_rtt_' + short + '"></td>' +
    '<td id="result_ip_' + short + '"></td>' +
    '</tr>';
}

function build_table() {
  var tbody = document.getElementById('nodes_tbody');
  var html = '';
  for (var i = 0; i < NODES.length; i++) html += row_html(NODES[i]);
  tbody.innerHTML = html;
}

/* ---------- progressive result fill (like the real check) ---------- */

function clear_fill_timers() {
  for (var i = 0; i < fill_timers.length; i++) clearTimeout(fill_timers[i]);
  fill_timers = [];
}

function start_fill(tool) {
  clear_fill_timers();
  for (var i = 0; i < NODES.length; i++) {
    (function (idx) {
      // staggered appearance, like nodes answering one after another
      var delay = 300 + idx * 90 + Math.floor(Math.random() * 80);
      var t = setTimeout(function () { fill_row(NODES[idx], tool); }, delay);
      fill_timers.push(t);
    })(i);
  }
}

function fill_row(node, tool) {
  var short = node[2];
  var d = result_data(node, tool);
  var res = document.getElementById('result_' + short);
  var rtt = document.getElementById('result_rtt_' + short);
  var ip = document.getElementById('result_ip_' + short);
  if (!res) return;
  res.innerHTML = '<div>' + d.result + '</div>';
  rtt.innerHTML = '<div>' + d.rtt + '</div>';
  ip.textContent = d.ip;
}

/* ---------- sorting ---------- */

var sort_state = { col: 'location', dir: 'u' };

function sort_table(th, col) {
  var dir = (sort_state.col === col && sort_state.dir === 'u') ? 'd' : 'u';
  var prev = document.querySelector('table.ping thead th.dir-u, table.ping thead th.dir-d');
  if (prev) prev.classList.remove('dir-u', 'dir-d');
  th.classList.add('dir-' + dir);
  sort_state = { col: col, dir: dir };
  apply_sort();
}

// rttNumeric extracts the sortable ms value from an rtt cell: rows like
// "1.2 / 3.4 / 5.6 ms" sort by the middle value, single-value rows
// (dns, xray: "812 ms") by their only number.
function rttNumeric(text, fallback) {
  var parts = String(text).split(' / ');
  var v = parts.length > 1 ? parseFloat(parts[1]) : parseFloat(text);
  return v || fallback || 0;
}

function sort_key(tr) {
  var short = tr.getAttribute('data-short');
  var col = sort_state.col;

  if (live.available) {
    // live mode: sort by what the row actually shows
    if (col === 'location') {
      var row = live.rows[short];
      return row ? row[1].toLowerCase() : short;
    }
    var resText = (tr.querySelector('td.result') || {}).textContent || '';
    var rttText = (tr.querySelector('td.rtt') || {}).textContent || '';
    if (col === 'result') {
      var m = resText.match(/(\d+)\s*\/\s*(\d+)/);
      var recv = m ? parseInt(m[1], 10) : 0;
      var avg = parseFloat(rttText.split(' / ')[1]) || 99999;
      return recv * 100000 - avg; // more received first, then faster
    }
    if (col === 'rtt') return rttNumeric(rttText, 99999);
    return (tr.querySelector('td:nth-child(4)') || {}).textContent || '';
  }

  var node = null;
  for (var i = 0; i < NODES.length; i++) { if (NODES[i][2] === short) { node = NODES[i]; break; } }
  if (!node) return '';
  var d = result_data(node, current_tool);
  if (col === 'location') return node[1].toLowerCase();
  if (col === 'result') {
    var m2 = d.result.match(/^(\d+)/);
    var recv2 = m2 ? parseInt(m2[1], 10) : 0;
    return recv2 * 100000 - DEMO_RTT[short][1]; // more received first, then faster
  }
  if (col === 'rtt') {
    return rttNumeric(d.rtt, 0);
  }
  return d.ip;
}

function apply_sort() {
  var tbody = document.getElementById('nodes_tbody');
  // only direct rows: the popover info tables contain nested <tr> elements
  var trs = Array.prototype.filter.call(tbody.children, function (el) { return el.tagName === 'TR'; });
  var mul = (sort_state.dir === 'u' ? 1 : -1);
  trs.sort(function (a, b) {
    var ka = sort_key(a), kb = sort_key(b);
    return (ka < kb ? -1 : ka > kb ? 1 : 0) * mul;
  });
  for (var i = 0; i < trs.length; i++) tbody.appendChild(trs[i]);
}

/* ---------- node popover ---------- */

function open_popover(ev, short) {
  ev.stopPropagation();
  close_popovers();
  var pop = document.getElementById('popover_id_' + short);
  if (!pop) return;
  pop.classList.remove('hidden');
  // position under the clicked name (popper-style, no library needed)
  var name = ev.currentTarget;
  var r = name.getBoundingClientRect();
  pop.style.position = 'fixed'; // coordinates are viewport-based, survive page scroll
  pop.style.left = Math.max(8, r.left + r.width / 2 - 110) + 'px';
  pop.style.top = (r.bottom + 6) + 'px';
}

function close_popovers() {
  var pops = document.querySelectorAll('.popover_container');
  for (var i = 0; i < pops.length; i++) pops[i].classList.add('hidden');
}

document.addEventListener('click', function (e) {
  if (!e.target.closest || !e.target.closest('.popover_container')) close_popovers();
});

/* ---------- misc UI (theme, ads, terminal, tools) ---------- */

function toggleIpMask() {
  var m0 = document.querySelectorAll('.masked0'), m1 = document.querySelectorAll('.masked1');
  var hidden0 = m0.length && m0[0].classList.contains('hidden');
  for (var i = 0; i < m0.length; i++) m0[i].classList.toggle('hidden', !hidden0);
  for (var j = 0; j < m1.length; j++) m1[j].classList.toggle('hidden', hidden0);
}

function ad_close(el) {
  if (el) el.style.display = 'none';
}

function show_terminal() {
  document.getElementById('terminal-container').style.display = 'block';
  document.getElementById('terminal-frame').innerHTML =
    '<pre style="margin:0; white-space:pre-wrap;">root@live-server:~$ ping 1.1.1.1\n' +
    'PING 1.1.1.1 (1.1.1.1) 56(84) bytes of data.\n' +
    '64 bytes from 1.1.1.1: icmp_seq=1 ttl=54 time=18.3 ms\n' +
    '64 bytes from 1.1.1.1: icmp_seq=2 ttl=54 time=17.9 ms\n' +
    '64 bytes from 1.1.1.1: icmp_seq=3 ttl=54 time=18.1 ms\n' +
    '^C\n--- 1.1.1.1 ping statistics ---\n' +
    '3 packets transmitted, 3 received, 0% packet loss\n' +
    'root@live-server:~$ </pre>';
}

function hide_terminal() {
  document.getElementById('terminal-container').style.display = 'none';
}

var TOOL_TITLES = {
  info: 'IP info', ping: 'Ping server', http: 'HTTP server',
  tcp: 'TCP port', udp: 'UDP port', dns: 'DNS server', xray: 'Xray test'
};

// share links pasted into the host input are an Xray check, not ping/http/…
var SHARE_LINK_RE = /^(vless|vmess|trojan|ss):\/\//i;

function switch_tool(tool, btn) {
  var btns = document.querySelectorAll('.buttons-old .action_btn');
  for (var i = 0; i < btns.length; i++) btns[i].classList.remove('active_btn');
  btn.classList.add('active_btn');

  if (live.available) {
    if (tool === 'info') { show_fleet_info(btn); return; }
    var inputVal = (document.getElementById('hostip').value || '').trim();
    if (tool === 'xray') {
      // a share link already sitting in the input field is used as-is
      var uri = SHARE_LINK_RE.test(inputVal) ? inputVal
        : prompt('Paste your share link (vless:// vmess:// trojan:// ss://):');
      if (uri === null) return;
      uri = (uri || '').trim();
      if (!uri) { alert('Share link is required'); return; }
      if (!SHARE_LINK_RE.test(uri)) {
        alert('That does not look like a share link (vless:// vmess:// trojan:// ss://).');
        return;
      }
      // reset header sort indicator like a fresh check
      var prevX = document.querySelector('table.ping thead th.dir-u, table.ping thead th.dir-d');
      if (prevX) prevX.classList.remove('dir-u', 'dir-d');
      var thX = document.querySelector('table.ping thead th[data-col="location"]');
      thX.classList.add('dir-u');
      sort_state = { col: 'location', dir: 'u' };
      run_check('xray', uri, 0);
      return;
    }
    if (SHARE_LINK_RE.test(inputVal)) {
      alert('That looks like an Xray share link — use the Xray button instead of ' + tool + '.');
      return;
    }
    var target = inputVal || TARGET_IP;
    var port = 0;
    if (tool === 'tcp' || tool === 'udp') {
      // `host:port` (or `[v6]:port`) in the input is the whole request — no extra prompt
      var pm = target.match(/^(.+):(\d{1,5})$/);
      if (pm && parseInt(pm[2], 10) >= 1 && parseInt(pm[2], 10) <= 65535 &&
          // bare IPv6 (many colons, no brackets) must not match "port=last group"
          (pm[1].indexOf(':') === -1 || pm[1].charAt(0) === '[')) {
        target = pm[1].replace(/^\[|\]$/g, ''); // strip IPv6 brackets if any
        port = parseInt(pm[2], 10);
      }
      if (port === 0) {
        var inp = prompt('Port to check:', '443');
        if (inp === null) return;
        port = parseInt(inp, 10) || 0;
        if (port < 1 || port > 65535) { alert('Invalid port'); return; }
      }
    }
    // reset header sort indicator like a fresh check
    var prev = document.querySelector('table.ping thead th.dir-u, table.ping thead th.dir-d');
    if (prev) prev.classList.remove('dir-u', 'dir-d');
    var th0 = document.querySelector('table.ping thead th[data-col="location"]');
    th0.classList.add('dir-u');
    sort_state = { col: 'location', dir: 'u' };
    run_check(tool, target, port);
    return;
  }

  current_tool = tool;
  var host = document.getElementById('hostip').value || TARGET_IP;
  document.getElementById('page_title').innerHTML =
    TOOL_TITLES[tool] + ' <div class="inline-block"><span class="break-all bg-neutral-200 dark:bg-zinc-600 px-1">' + host + '</span></div>';
  // reset header sort indicator like a fresh check
  var prev2 = document.querySelector('table.ping thead th.dir-u, table.ping thead th.dir-d');
  if (prev2) prev2.classList.remove('dir-u', 'dir-d');
  var th0b = document.querySelector('table.ping thead th[data-col="location"]');
  th0b.classList.add('dir-u');
  sort_state = { col: 'location', dir: 'u' };
  render_xray_banner(tool === 'xray' ? DEMO_XRAY_META : null);
  build_table();
  if (tool === 'info') fill_info();
  else start_fill(tool);
}

function fill_info() {
  // Info tab: summary block instead of the per-node table
  var tbody = document.getElementById('nodes_tbody');
  tbody.innerHTML = '<tr><td colspan="4"><table class="table-auto w-full">' +
    '<tr><td>IP address</td><td>' + TARGET_IP + '</td></tr>' +
    '<tr><td>Country</td><td>Germany</td></tr>' +
    '<tr><td>Region</td><td>Bavaria</td></tr>' +
    '<tr><td>City</td><td>Nuremberg</td></tr>' +
    '<tr><td>ASN</td><td>AS24940 Hetzner Online GmbH</td></tr>' +
    '</table></td></tr>';
}

/* ---------- boot ---------- */

document.addEventListener('DOMContentLoaded', async function () {
  if (await detect_live()) {
    await boot_live();
  } else {
    // offline demo: simulated data, works from file://
    build_table();
    start_fill('ping');
  }
});

/* ---------- account, limits and payments (talks to /api/me, /auth/* and /api/buy) ---------- */

// What the server says about the visitor: signed in or not, the paid plan,
// how many tests are left, what a payment buys and which logins the site offers.
var me = {
  loaded: false, authenticated: false, user: null, plan: { active: false }, quota: null,
  login: { google: false }, offer: { available: false }, free_limit: 5
};

function load_me() {
  return api('/api/me').then(function (m) {
    me = m;
    me.loaded = true;
    render_auth();
    if (live.idle) show_idle_hint(); // the hint quotes the allowance
  }).catch(function () {
    me.loaded = false;
    render_auth();
  });
}

// quota_text names an allowance ("3 of 5 free tests left today",
// "412 of 500 tests left this month").
function quota_text(q) {
  if (!q || q.unlimited) return '';
  var noun = (q.limit === 1 ? ' test' : ' tests');
  return q.kind === 'plan'
    ? q.remaining + ' of ' + q.limit + noun + ' left this month'
    : q.remaining + ' of ' + q.limit + ' free' + noun + ' left today';
}

var GOOGLE_G =
  '<svg viewBox="0 0 48 48" aria-hidden="true">' +
  '<path fill="#EA4335" d="M24 9.5c3.54 0 6.71 1.22 9.21 3.6l6.85-6.85C35.9 2.38 30.47 0 24 0 14.62 0 6.51 5.38 2.56 13.22l7.98 6.19C12.43 13.72 17.74 9.5 24 9.5z"/>' +
  '<path fill="#4285F4" d="M46.98 24.55c0-1.57-.15-3.09-.38-4.55H24v9.02h12.94c-.58 2.96-2.26 5.48-4.78 7.18l7.73 6c4.51-4.18 7.09-10.36 7.09-17.65z"/>' +
  '<path fill="#FBBC05" d="M10.53 28.59c-.48-1.45-.76-2.99-.76-4.59s.27-3.14.76-4.59l-7.98-6.19C.92 16.46 0 20.12 0 24c0 3.88.92 7.54 2.56 10.78l7.97-6.19z"/>' +
  '<path fill="#34A853" d="M24 48c6.48 0 11.93-2.13 15.89-5.81l-7.73-6c-2.15 1.45-4.92 2.3-8.16 2.3-6.26 0-11.57-4.22-13.47-9.91l-7.98 6.19C6.51 42.62 14.62 48 24 48z"/>' +
  '</svg>';

function fmt_date(iso) {
  var d = new Date(iso);
  return isNaN(d.getTime()) ? '' : d.toISOString().slice(0, 10);
}

// ---- payments ----

// can_buy: the site takes payments, and there is an account to put them on.
function can_buy() {
  return !!(me.authenticated && me.offer && me.offer.available);
}

function offer_text() {
  var o = me.offer || {};
  return 'Get ' + o.tests + ' tests for ' + o.currency + ' ' + o.price;
}

// buy_button is the purchase button as HTML.
function buy_button(extra) {
  if (!can_buy()) return '';
  return '<button type="button" class="auth-buy' + (extra ? ' ' + extra : '') +
    '" onclick="return buy(event)">' + escapeHtml(offer_text()) + '</button>';
}

// buy opens a payment and sends the browser to Heleket's payment page.
function buy(ev) {
  if (ev) ev.preventDefault();
  var btn = ev && ev.currentTarget;
  if (btn) { btn.disabled = true; btn.textContent = 'Opening the payment…'; }
  api('/api/buy', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}'
  }).then(function (r) {
    location.href = r.url;
  }).catch(function (e) {
    if (btn) { btn.disabled = false; btn.textContent = offer_text(); }
    show_pay_notice(e.message || 'The payment could not be started. Please try again.');
  });
  return false;
}

function show_pay_notice(text) {
  var body = document.getElementById('pay-banner-body');
  var el = document.getElementById('pay-banner');
  if (!body || !el) return;
  body.textContent = text;
  el.classList.remove('hidden');
  el.style.display = 'block';
}

// follow_payment runs when Heleket sends the browser back from its payment
// page: it asks the server how the payment is going until the page is settled.
function follow_payment(order) {
  var tries = 0;
  // the order id is a reference for its owner, not for the address bar
  history.replaceState(null, '', location.pathname);
  show_pay_notice('Waiting for the payment to be confirmed. This message updates by itself.');
  function later(ms) {
    if (++tries < 20) live.payTimer = setTimeout(tick, ms);
    else show_pay_notice('The payment is not confirmed yet. If you have paid, your tests appear by themselves as soon as the network confirms. Reload this page in a few minutes.');
  }
  function tick() {
    api('/api/order/' + encodeURIComponent(order)).then(function (o) {
      var p = o.plan || {};
      if (o.status === 'paid') {
        show_pay_notice('Payment received. ' + (p.active
          ? 'Your plan runs until ' + fmt_date(p.until) + ', with ' + p.left + (p.left === 1 ? ' test' : ' tests') + ' left this month.'
          : 'Your tests have been added.'));
        load_me();
      } else if (o.status === 'failed') {
        show_pay_notice('The payment was not completed. Nothing has been added to your account.');
        load_me();
      } else {
        later(3000);
      }
    }).catch(function () { later(5000); });
  }
  tick();
}

// ---- account area and limit banner ----

// render_auth fills the account area: login buttons, or the signed-in user.
function render_auth() {
  var el = document.getElementById('auth-area');
  if (!el) return;
  if (!me.loaded) { el.innerHTML = ''; return; }

  if (me.authenticated && me.user) {
    var u = me.user, p = me.plan || {}, meta;
    if (!p.active) {
      meta = '<span class="auth-meta">' + escapeHtml(quota_text(me.quota)) + '</span>';
    } else if (me.quota && me.quota.kind === 'plan') {
      meta = '<span class="auth-pro">Pro</span><span class="auth-meta">' + escapeHtml(quota_text(me.quota)) +
        ' · until ' + escapeHtml(fmt_date(p.until)) + '</span>';
    } else {
      // the month's tests are used up; the free ones are counting now
      meta = '<span class="auth-pro">Pro</span><span class="auth-meta">This month’s ' + escapeHtml(p.tests) + ' tests are used' +
        (p.month_ends < p.until ? ' · more on ' + escapeHtml(fmt_date(p.month_ends)) : '') + '</span>' +
        '<span class="auth-meta">' + escapeHtml(quota_text(me.quota)) + '</span>';
    }
    el.innerHTML = '<span class="auth-user">' +
      (u.picture ? '<img src="' + escapeHtml(u.picture) + '" alt="" referrerpolicy="no-referrer" />' : '') +
      '<span class="auth-name" title="' + escapeHtml(u.account || '') + '">' +
      escapeHtml(u.name || u.email || u.username || 'Account') + '</span></span>' + meta +
      buy_button() +
      '<a class="auth-logout" href="#" onclick="return logout(event)">Log out</a>';
    return;
  }

  var html = '';
  if (me.login.google) html += '<a class="siwg" href="/auth/google/start"><span class="g-badge">' + GOOGLE_G + '</span>Sign in with Google</a>';
  var left = quota_text(me.quota);
  if (left) html += '<span class="auth-quota">' + escapeHtml(left) + '</span>';
  el.innerHTML = html;
}

function logout(ev) {
  if (ev) ev.preventDefault();
  fetch('/auth/logout', { method: 'POST' }).then(function () { location.replace('/'); },
    function () { location.replace('/'); });
  return false;
}

function show_limit_banner() {
  var q = me.quota || {};
  var limit = q.limit || me.free_limit || 'the day’s';
  var p = me.plan || {};
  var text;
  if (me.authenticated && p.active && p.tests) {
    text = 'You have used this month’s ' + escapeHtml(p.tests) + ' tests of your plan and all ' + escapeHtml(limit) + ' free tests for today.';
  } else if (me.authenticated) {
    text = 'You have used all ' + escapeHtml(limit) + ' free tests on this account for today.';
  } else {
    text = 'You have used all ' + escapeHtml(limit) + ' free tests from this address for today.';
  }
  var next = 'The limit lifts at midnight UTC.';
  if (can_buy()) next = buy_button('auth-buy-lg') + ' <span class="auth-meta">The limit lifts at midnight UTC.</span>';
  else if (!me.authenticated && me.offer && me.offer.available) {
    next = 'Sign in with Google, then ' + escapeHtml(offer_text().charAt(0).toLowerCase() + offer_text().slice(1)) +
      '. <span class="auth-meta">The limit lifts at midnight UTC.</span>';
  } else if (me.pro_contact) {
    next = escapeHtml(me.pro_contact) + ' <span class="auth-meta">The limit lifts at midnight UTC.</span>';
  }
  document.getElementById('limit-banner-body').innerHTML = text + ' ' + next;
  var el = document.getElementById('limit-banner');
  el.classList.remove('hidden');
  el.style.display = 'block';
}

function hide_limit_banner() {
  var el = document.getElementById('limit-banner');
  if (!el) return;
  el.classList.add('hidden');
  el.style.display = 'none';
}

// Opening the page costs nothing: a check runs only when the visitor asks
// for one, because every check is one of the day's tests.
function show_idle_hint() {
  live.idle = true;
  document.getElementById('page_title').textContent = 'Check a host or an IP address';
  var left = quota_text(me.quota);
  document.getElementById('nodes_tbody').innerHTML =
    '<tr><td colspan="4"><div class="idle-hint">Enter a hostname or IP address above, then pick Ping, HTTP, TCP port, UDP port, DNS or Xray. ' +
    'Each check is one test — ' + escapeHtml(left ? left.charAt(0).toLowerCase() + left.slice(1) + '.' : 'a few tests are free every day.') +
    '</div></td></tr>';
}

/* ---------- live mode (talks to the Go backend when served by it) ---------- */

var live = {
  available: false,
  checkId: null,
  pollTimer: null,
  tool: 'ping',
  target: '1.1.1.1',
  port: 0,
  busy: false, // a check is being started: further clicks are ignored
  idle: true,  // nothing was asked for yet: the page shows the hint
  rows: {},   // node_id -> [flag, loc, node_id, ip, dc, isp, asn]
  order: []   // node ids in current display order
};

function api(path, opts) {
  return fetch(path, opts).then(function (r) {
    return r.json().then(function (j) {
      if (!r.ok) {
        // keep status and payload: a refused check (429) needs more than a red line
        var e = new Error(j && j.error ? j.error : 'HTTP ' + r.status);
        e.status = r.status;
        e.data = j;
        throw e;
      }
      return j;
    });
  });
}

async function detect_live() {
  try {
    var h = await api('/api/health');
    live.available = !!(h && h.status === 'ok');
  } catch (e) {
    live.available = false;
  }
  return live.available;
}

async function boot_live() {
  // connected-nodes badge in the donate banner
  api('/api/health').then(function (h) {
    var el = document.getElementById('live-nodes-count');
    if (el) el.textContent = h.connected_nodes;
  }).catch(function () {});
  await load_me();

  var params = new URLSearchParams(location.search);
  var report = params.get('report');
  if (report) {
    live.idle = false;
    load_report(report);
    return;
  }
  // No check on arrival: it would silently use up one of the day's free
  // tests, including on the way back from a login.
  show_idle_hint();
  // back from the payment page: say whether the payment has arrived
  var paid = params.get('paid');
  if (paid && /^[A-Za-z0-9_-]{1,64}$/.test(paid)) follow_payment(paid);
}

function set_live_title(tool, target, port) {
  var names = { info: 'IP info', ping: 'Ping server', http: 'HTTP server', tcp: 'TCP port', udp: 'UDP port', dns: 'DNS server', xray: 'Xray test' };
  var t = (names[tool] || tool) + ' ';
  if ((tool === 'tcp' || tool === 'udp') && port) t += port + ' / ';
  t += '<div class="inline-block"><span class="break-all bg-neutral-200 dark:bg-zinc-600 px-1">' + escapeHtml(target) + '</span></div>';
  document.getElementById('page_title').innerHTML = t;
}

function escapeHtml(s) {
  return String(s).replace(/[&<>"']/g, function (c) {
    return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
  });
}

function run_check(tool, target, port) {
  if (live.busy) return; // a double click is one test, not two
  clear_live();
  hide_limit_banner();
  live.idle = false;
  live.busy = true;
  live.tool = tool;
  live.target = target;
  live.port = port || 0;
  set_live_title(tool, target, live.port);

  api('/api/check', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ probe: tool, target: target, port: live.port })
  }).then(function (resp) {
    live.checkId = resp.request_id;
    load_me(); // a test was taken: the account area shows what is left
    poll_report();
  }).catch(function (e) {
    if (e.status === 429) {
      // the day's allowance is spent: say so, and how to get more
      if (e.data && e.data.quota) me.quota = e.data.quota;
      load_me();
      document.getElementById('nodes_tbody').innerHTML = '';
      show_limit_banner();
    } else {
      show_live_error(e.message);
    }
  }).then(function () {
    live.busy = false;
  }, function () {
    live.busy = false;
  });
}

function load_report(id) {
  clear_live();
  live.checkId = id;
  poll_report(true);
}

function clear_live() {
  if (live.pollTimer) { clearTimeout(live.pollTimer); live.pollTimer = null; }
  live.checkId = null;
  live.rows = {};
  live.order = [];
  live.xrayMeta = null;
  render_xray_banner(null);
}

function poll_report(immediate) {
  live.pollTimer = setTimeout(function () {
    api('/api/check/' + live.checkId).then(function (rep) {
      render_report(rep);
      if (rep.check && rep.check.status !== 'done') poll_report();
    }).catch(function () {
      poll_report(); // transient error — keep polling
    });
  }, immediate ? 0 : 1200);
}

function render_report(rep) {
  if (rep.check) {
    // permalink views (load_report) never ran switch_tool: take the
    // formatter set from the report's own probe
    live.tool = rep.check.probe;
    set_live_title(rep.check.probe, rep.check.target, live.port);
  }
  if (rep.check && rep.check.probe === 'xray') {
    live.xrayMeta = rep.check.xray || null;
    render_xray_banner(live.xrayMeta);
  } else {
    render_xray_banner(null);
  }
  var nodes = rep.nodes || [];
  // rebuild rows only when the node set changes (keeps preloaders stable)
  var changed = nodes.length !== live.order.length;
  if (!changed) {
    for (var i = 0; i < nodes.length; i++) {
      if (live.order[i] !== nodes[i].node_id) { changed = true; break; }
    }
  }
  if (changed) {
    live.rows = {};
    live.order = [];
    var html = '';
    for (var j = 0; j < nodes.length; j++) {
      var n = nodes[j];
      var loc = (n.location.country || 'Unknown') + ', ' + (n.location.city || '');
      var row = [n.location.country_code || 'xx', loc, n.node_id, '', '', n.location.isp || '', n.location.asn || ''];
      live.rows[n.node_id] = row;
      live.order.push(n.node_id);
      html += row_html(row);
    }
    document.getElementById('nodes_tbody').innerHTML = html;
  }
  update_live_cells(nodes);
}

// render_xray_banner shows the share-link metadata of the current xray
// check (server endpoint, IP, location). Without meta (no data yet, or a
// non-xray check) the banner is hidden.
function render_xray_banner(meta) {
  var el = document.getElementById('xray-banner');
  if (!el) return;
  if (!meta) {
    el.classList.add('hidden');
    el.style.display = 'none';
    return;
  }
  var body = document.getElementById('xray-banner-body');
  if (!body) return;
  var cc = meta.location && meta.location.country_code;
  var flag = (cc && cc !== 'xx')
    ? '<img class="flag inline" src="images/flags2/' + escapeHtml(cc) + '.svg" alt="' + escapeHtml(cc) + '" /> '
    : '';
  var endpoint = escapeHtml(meta.protocol || 'xray') + '://' +
    escapeHtml(meta.host || '') + ':' + escapeHtml(meta.port || '');
  var remark = meta.remark ? escapeHtml(meta.remark) + ' — ' : '';
  var loc = '';
  if (meta.location && meta.location.country) {
    loc = ' &middot; Location: ' + escapeHtml(meta.location.country +
      (meta.location.city ? ', ' + meta.location.city : ''));
  }
  body.innerHTML = flag + '<b>' + remark + endpoint + '</b>' +
    (meta.ip ? ' &middot; Server IP: ' + escapeHtml(meta.ip) : '') + loc;
  el.classList.remove('hidden');
  el.style.display = 'block';
}

function update_live_cells(nodes) {
  for (var i = 0; i < nodes.length; i++) {
    var n = nodes[i];
    var row = live.rows[n.node_id];
    if (row && n.data && n.data.ip) row[3] = n.data.ip;

    var res = document.getElementById('result_' + cssEsc(n.node_id));
    var rtt = document.getElementById('result_rtt_' + cssEsc(n.node_id));
    var ip = document.getElementById('result_ip_' + cssEsc(n.node_id));
    if (!res || n.status === 'pending' || n.status === 'sent') continue; // keep the preloader

    res.innerHTML = '<div>' + fmt_live_result(n) + '</div>';
    rtt.innerHTML = '<div>' + fmt_live_rtt(n) + '</div>';
    if (live.tool === 'xray') {
      // xray rows show the config's server IP with its country flag
      var cc = live.xrayMeta && live.xrayMeta.location && live.xrayMeta.location.country_code;
      ip.innerHTML = (cc && cc !== 'xx'
        ? '<img class="flag inline" src="images/flags2/' + escapeHtml(cc) + '.svg" alt=""> '
        : '') + escapeHtml((n.data && n.data.ip) || '');
    } else {
      ip.textContent = (n.data && n.data.ip) || '';
    }
  }
}

function cssEsc(s) {
  return s.replace(/([^a-zA-Z0-9_])/g, '\\$1');
}

function errSpan(text, full) {
  var t = String(text || '');
  var shown = t.length > 60 ? t.slice(0, 60) + '…' : t;
  var title = full ? ' title="' + escapeHtml(t) + '"' : '';
  return '<span class="error"' + title + '>' + escapeHtml(shown) + '</span>';
}

// raw node errors ("dial tcp 1.2.3.4:443: connect: connection refused") are
// for the hover tooltip; the cell shows a short classified label instead.
function shortError(err) {
  var e = String(err || '').toLowerCase();
  if (!e) return 'error';
  if (e.indexOf('refused') >= 0) return 'refused';
  if (e.indexOf('timeout') >= 0 || e.indexOf('i/o timeout') >= 0 || e.indexOf('packets lost') >= 0) return 'timeout';
  if (e.indexOf('no route to host') >= 0) return 'no route';
  if (e.indexOf('unreachable') >= 0) return 'unreachable';
  if (e.indexOf('permission denied') >= 0 || e.indexOf('not permitted') >= 0) return 'no permission';
  if (e.indexOf('blocked') >= 0) return 'blocked';
  var t = String(err);
  return t.length > 40 ? t.slice(0, 40) + '…' : t;
}

function fmt_live_result(n) {
  var d = n.data || {};
  if (live.tool === 'xray') {
    // keep '0 / 0' out of the Result column: xray has no packet counts
    if (n.status === 'error' || n.status === 'timeout') return errSpan(shortError(n.error) || 'timeout', true);
    return 'OK';
  }
  if (n.status === 'timeout') return errSpan('timeout');
  if (n.status === 'error') {
    if (live.tool === 'ping') return errSpan('0 / 4', true); // packets sent, none received
    return errSpan(shortError(n.error), true);
  }
  switch (live.tool) {
    case 'ping': return (d.received != null ? d.received + ' / ' + d.total : '—');
    case 'http': return d.status_code ? d.status_code + ' OK' : '—';
    case 'tcp':  return 'Connected';
    case 'udp':  return 'Reachable';
    case 'dns':  return d.ip || (d.records && d.records[0]) || '—';
  }
  return '—';
}

function fmt_live_rtt(n) {
  var d = n.data || {};
  if (n.status === 'error' || n.status === 'timeout') {
    return errSpan(n.status === 'timeout' ? 'timeout' : shortError(n.error), true);
  }
  if (live.tool === 'xray') {
    // single tunneled-request delay, like dns — no switch case matches,
    // so format it here as whole milliseconds
    return d.time_ms != null ? d.time_ms.toFixed(0) + ' ms' : '';
  }
  switch (live.tool) {
    case 'ping':
      return d.min_ms != null ? d.min_ms.toFixed(1) + ' / ' + d.avg_ms.toFixed(1) + ' / ' + d.max_ms.toFixed(1) + ' ms' : '';
    case 'http':
      return d.time_ms != null ? (d.time_ms / 1000).toFixed(3) + ' s' : '';
    case 'tcp':
    case 'udp':
      return d.time_ms != null ? d.time_ms.toFixed(1) + ' ms' : '';
    case 'dns':
      return d.time_ms != null ? d.time_ms.toFixed(1) + ' ms' : '';
  }
  return '';
}

function show_live_error(msg) {
  document.getElementById('nodes_tbody').innerHTML =
    '<tr><td colspan="4"><span class="error">' + escapeHtml(msg) + '</span></td></tr>';
}

function show_fleet_info(btn) {
  live.idle = false; // the visitor asked for something: never fall back to the hint
  set_live_title('info', 'connected nodes', 0);
  api('/api/nodes').then(function (list) {
    if (!list.length) {
      show_live_error('No active nodes yet — be the first to donate one!');
      return;
    }
    var html = '';
    for (var i = 0; i < list.length; i++) {
      var n = list[i];
      html += '<tr><td class="pl-1">' + (i + 1) + '</td>' +
        '<td class="location whitespace-nowrap"><img class="flag inline" src="images/flags2/' + escapeHtml(n.country_code) + '.svg" alt="" /> ' + escapeHtml(n.country + ', ' + n.city) + '</td>' +
        '<td class="pl-1">' + escapeHtml(n.isp || '') + '</td>' +
        '<td class="pl-1">' + escapeHtml(n.asn || '') + '</td></tr>';
    }
    document.getElementById('nodes_tbody').innerHTML =
      '<tr><th class="pl-1">#</th><th class="pl-1">Location</th><th class="pl-1">ISP</th><th class="pl-1">ASN</th></tr>' + html;
  }).catch(function (e) { show_live_error(e.message); });
}
