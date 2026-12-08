const byId = id => document.getElementById(id);
const page = byId("page");
let books = [];
let current;
let number;

function showPage(value) {
  number = value;
  page.alt = current.title + " · 第 " + number + " 页";
  page.src = "/api/books/" + current.id + "/pages/" + number;
  byId("position").textContent = number + " / " + current.pages;
  byId("prev").disabled = number === 1;
  byId("next").disabled = number === current.pages;
  byId("error").textContent = "";
}

function navigate() {
  const id = location.hash.slice(1);
  current = books.find(book => book.id === id);
  byId("reader").hidden = !current;
  byId("shelf").hidden = !!current;
  byId("error").textContent = "";
  if (current) {
    byId("title").textContent = current.title;
    showPage(1);
  }
}
page.onerror = () => { byId("error").textContent = "无法加载这一页"; };
byId("prev").onclick = () => showPage(number - 1);
byId("next").onclick = () => showPage(number + 1);
window.addEventListener("hashchange", navigate);

try {
  const response = await fetch("/api/books");
  if (!response.ok) throw new Error();
  books = await response.json();
  for (const book of books) {
    const link = document.createElement("a");
    link.href = "#" + book.id;
    const cover = document.createElement("img");
    cover.alt = "";
    cover.src = "/api/books/" + book.id + "/pages/1";
    link.append(cover, document.createTextNode(book.title));
    byId("books").append(link);
  }
  if (!books.length) byId("books").textContent = "书库中还没有漫画";
  navigate();
} catch {
  byId("error").textContent = "无法加载书目，请刷新重试";
}
